import { describe, it, expect, vi, beforeEach } from "vitest";
import { STALENESS_WINDOW_MS, type ReachEndpoint } from "./reachability";
import {
  ladder,
  ladderObserved,
  rungHint,
  sessionWord,
  endpointNotice,
  retryRefusal,
  retryEndpoint,
  retryWaiting,
  RETRY_WAIT_MS,
  keyRefusal,
  keyNoun,
  trustOfferedKey,
  trustRefusal,
  KEY_CHANGE_CAUSES,
  silentDatagram,
  portClosedDatagram,
} from "./session";
import { uuidFor } from "./testids";
import { marked } from "../testing/server";

const now = Date.parse("2026-10-23T12:00:00Z");
const ago = (ms: number) => new Date(now - ms).toISOString();

const ep = (over: Partial<ReachEndpoint>): ReachEndpoint =>
  ({ id: uuidFor("ep-1"), endpoint: "telnet", transport: "telnet", reachability: null, layers: [], history: [], ...over }) as ReachEndpoint;
const ping = (up: boolean) => ({ layer: "ping", check: "icmp-reachable", value: up ? "up" : "down", ts: ago(5_000) });
const port = (open: boolean) => ({ layer: "port", check: "tcp-open", value: open ? "open" : "closed", ts: ago(5_000) });

// A held session reads its state, aged (ADR-0150): a state is stored only on a
// transition, so an up session from last week is fine while the endpoint
// keeps delivering, and any state is stale once nothing has arrived for the
// staleness window.
describe("sessionWord", () => {
  it("is null for an endpoint that never held a session", () => {
    expect(sessionWord(ep({}), now)).toBeNull();
  });
  it("is the state while the endpoint keeps delivering, however old the transition", () => {
    const e = ep({ session: { state: "up", ts: ago(7 * 86_400_000) }, last_seen: ago(3_000) });
    expect(sessionWord(e, now)).toBe("up");
  });
  it("is stale once nothing has arrived for the staleness window", () => {
    const e = ep({ session: { state: "up", ts: ago(7 * 86_400_000) }, last_seen: ago(STALENESS_WINDOW_MS + 1_000) });
    expect(sessionWord(e, now)).toBe("stale");
  });
  it("ages by the transition itself before any last_seen stamp", () => {
    expect(sessionWord(ep({ session: { state: "rejected", ts: ago(10_000) } }), now)).toBe("rejected");
    expect(sessionWord(ep({ session: { state: "rejected", ts: ago(STALENESS_WINDOW_MS + 1) } }), now)).toBe("stale");
  });
});

// The notice says why an endpoint is not collecting where an operator can act
// on it (#1059, #1110): a refusal, whatever met it (a held session, the
// reachability probe, a poll), and a down session. An up session's empty
// reason, or a recovering one's, is not news.
describe("endpointNotice", () => {
  const gate = (over: Partial<NonNullable<ReachEndpoint["rejection"]>> = {}) => ({ rung: "authenticated" as const, class: "auth", ts: ago(20_000), ...over });

  // http and https hold no session (#902): a credentialed request's 401 and a
  // changed certificate key gate the endpoint, and the notice reads the gate's
  // own reason, its Retry waiting on the gate's publish time; the certificate
  // gate's keys are what Trust this key renders.
  it("says why an http credential or an https certificate was refused, with no session", () => {
    const authGate = ep({ endpoint: "http", transport: "http", rejection: gate({ reason: "auth: the component refused the credential (401)" }) });
    expect(endpointNotice(authGate, now)).toEqual({ kind: "rejected", reason: "auth: the component refused the credential (401)", waitTS: ago(20_000) });
    const certGate = ep({
      endpoint: "https",
      transport: "https",
      rejection: gate({ rung: "responsive", class: "certificate", reason: "certificate: the certificate's public key changed", pinned_key: "SHA256:aaa", offered_key: "SHA256:bbb" }),
    });
    expect(endpointNotice(certGate, now)?.reason).toBe("certificate: the certificate's public key changed");
    expect(keyRefusal(certGate)).toEqual({ class: "certificate", pinned: "SHA256:aaa", offered: "SHA256:bbb" });
    expect(keyRefusal(authGate)).toBeNull();
  });

  it("says why a rejected session was refused, in its own words where its gate carries none", () => {
    const e = ep({ session: { state: "rejected", ts: ago(1_000), reason: "auth: auth rejected" }, rejection: gate() });
    expect(endpointNotice(e, now)).toEqual({ kind: "rejected", reason: "auth: auth rejected", waitTS: ago(1_000) });
  });

  // A restarted outpost starts the session rejected under the gate it adopted,
  // and the session's reason is then the outpost's placeholder; the gate keeps
  // the refusal's own words (review of #1110), so they lead.
  it("reads the gate's reason over a restarted session's placeholder", () => {
    const e = ep({
      session: { state: "rejected", ts: ago(1_000), reason: "auth: refused under this connection fingerprint before the outpost restarted" },
      rejection: gate({ reason: "auth: auth rejected" }),
    });
    expect(endpointNotice(e, now)?.reason).toBe("auth: auth rejected");
  });

  it("says why a down session gave up, while it is fresh", () => {
    const e = ep({ session: { state: "down", ts: ago(1_000), reason: "5 consecutive attempts failed" }, last_seen: ago(1_000) });
    expect(endpointNotice(e, now)).toEqual({ kind: "down", reason: "5 consecutive attempts failed", waitTS: ago(1_000) });
    expect(endpointNotice({ ...e, last_seen: ago(STALENESS_WINDOW_MS + 1) }, now)).toBeNull();
  });

  it("says nothing for the other states, an empty reason, or an endpoint with neither session nor gate", () => {
    expect(endpointNotice(ep({ session: { state: "up", ts: ago(1_000), reason: "connected" } }), now)).toBeNull();
    expect(endpointNotice(ep({ session: { state: "recovering", ts: ago(1_000), reason: "connection lost: EOF" } }), now)).toBeNull();
    expect(endpointNotice(ep({ session: { state: "rejected", ts: ago(1_000) } }), now)).toBeNull();
    expect(endpointNotice(ep({}), now)).toBeNull();
  });

  it("still says why a rejected session was refused once stale: the last thing it said is what needs fixing", () => {
    const e = ep({ session: { state: "rejected", ts: ago(STALENESS_WINDOW_MS + 1), reason: "auth: auth rejected" } });
    expect(endpointNotice(e, now)?.kind).toBe("rejected");
  });

  // #1110: a gate set by the reachability probe alone, on an endpoint holding
  // no session, is the same refusal and says why in the gate's own reason.
  it.each([
    ["tls", "responsive", "certificate", "certificate: the certificate failed verification: x509: certificate signed by unknown authority"],
    ["udp", "responsive", "auth", "auth: ERR 401 not authorized"],
    ["snmp", "authenticated", "auth", "auth: the agent answered authorizationError for the community"],
    ["ssh", "authenticated", "auth", "auth: the component refused the probe's credential"],
  ] as const)("says why a %s probe was refused with no held session", (transport, rung, cls, reason) => {
    const e = ep({ endpoint: transport, transport, rejection: gate({ rung, class: cls, reason }) });
    expect(endpointNotice(e, now)).toEqual({ kind: "rejected", reason, waitTS: ago(20_000) });
  });

  it("names the class when the gate carries no reason (a gate published before it did)", () => {
    const n = endpointNotice(ep({ transport: "snmp", rejection: gate() }), now);
    expect(n?.kind).toBe("rejected");
    expect(n?.reason).toMatch(/^auth: /);
    expect(endpointNotice(ep({ transport: "tls", rejection: gate({ rung: "responsive", class: "certificate" }) }), now)?.reason).toMatch(/^certificate: /);
  });

  it("holds a refusal over a session that has not caught up, waiting on the session's own transitions", () => {
    const e = ep({ session: { state: "up", ts: ago(1_000) }, rejection: gate({ reason: "auth: the component refused the credential" }) });
    expect(endpointNotice(e, now)).toEqual({ kind: "rejected", reason: "auth: the component refused the credential", waitTS: ago(1_000) });
  });
});

// The ladder (ADR-0158), bottom up: reachable is a ping and only informational,
// responsive is the transport and the gate, authenticated is the login.
// A ladder of nothing but unknown rungs claims nothing (#1454): an endpoint no
// probe has ever answered for has no rung to show, and a chip named for a rung
// beside no observation reads as a verdict it does not have.
describe("ladderObserved", () => {
  it("is false for an endpoint nothing has measured, whatever its transport", () => {
    expect(ladderObserved(ep({}))).toBe(false);
    expect(ladderObserved(ep({ transport: "icmp" }))).toBe(false);
  });
  it("is true once any rung has an observation", () => {
    expect(ladderObserved(ep({ layers: [ping(false)] }))).toBe(true);
    expect(ladderObserved(ep({ layers: [port(true)] }))).toBe(true);
  });
  it("is true for a gated endpoint, whose rungs a refusal holds", () => {
    expect(ladderObserved(ep({ rejection: { rung: "responsive", class: "protocol", ts: ago(1_000) } }))).toBe(true);
  });
});

describe("ladder", () => {
  it("reads a ping that failed beside a transport that answered: informational, not the gate", () => {
    const rungs = ladder(ep({ layers: [ping(false), port(true)], responsive: { value: "up", ts: ago(5_000) } }));
    expect(rungs.map((r) => [r.key, r.status, r.role])).toEqual([
      ["reachable", "fail", "informational"],
      ["responsive", "pass", "gate"],
    ]);
  });
  it("falls back to the tcp connect for the transport rung when no protocol answer was recorded", () => {
    const rungs = ladder(ep({ transport: "tcp", layers: [ping(true), port(false)] }));
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "fail"],
    ]);
  });
  it("reads an unmeasured rung as unknown rather than failed", () => {
    expect(ladder(ep({})).map((r) => [r.key, r.status])).toEqual([
      ["reachable", "unknown"],
      ["responsive", "unknown"],
    ]);
  });
  it("adds the login rung once a login was tried", () => {
    const rungs = ladder(ep({ layers: [ping(true)], responsive: { value: "up", ts: ago(1) }, authenticated: { value: "yes", ts: ago(1) } }));
    expect(rungs.map((r) => [r.key, r.status, r.role])).toEqual([
      ["reachable", "pass", "informational"],
      ["responsive", "pass", "gate"],
      ["authenticated", "pass", "login"],
    ]);
  });
  it("holds the rung an auth refusal gates, the rungs below still observed", () => {
    const rungs = ladder(
      ep({
        layers: [ping(true)],
        responsive: { value: "up", ts: ago(1) },
        authenticated: { value: "no", ts: ago(1) },
        rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      }),
    );
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "pass"],
      ["authenticated", "held"],
    ]);
  });
  it("holds the transport rung for a host-key refusal and leaves the login above it untried", () => {
    const rungs = ladder(
      ep({
        transport: "ssh",
        layers: [ping(true), port(true)],
        authenticated: { value: "yes", ts: ago(60_000), untried: true },
        rejection: { rung: "responsive", class: "host-key", ts: "2026-10-23T11:58:00.000Z" },
      }),
    );
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "held"],
      ["authenticated", "untried"],
    ]);
  });
  // The login is attempted only once the transport answers (ADR-0158): when
  // the transport rung fails, the login above it was not tried this time, so
  // an earlier yes is not shown as current (an snmp agent gone silent, #821).
  // The read says so (untried, #4021); the ladder draws its answer.
  it("reads the login above a failed transport rung as untried, not its last verdict", () => {
    const rungs = ladder(
      ep({
        transport: "snmp",
        layers: [ping(true)],
        responsive: { value: "down", ts: ago(1) },
        authenticated: { value: "yes", ts: ago(60_000), untried: true },
      }),
    );
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "fail"],
      ["authenticated", "untried"],
    ]);
  });
  it("takes whether the login was tried from the read, not from the rungs below", () => {
    const rungs = ladder(ep({ responsive: { value: "up", ts: ago(1) }, authenticated: { value: "yes", ts: ago(60_000), untried: true } }));
    expect(rungs.at(-1)).toMatchObject({ key: "authenticated", status: "untried" });
  });
  // Beneath snmp's auth gate the get carries the refused community, so it is
  // not sent: the transport rung reads untried, not failed (#821).
  it("reads an snmp transport rung beneath its auth gate as untried", () => {
    const rungs = ladder(
      ep({
        transport: "snmp",
        layers: [ping(true)],
        responsive: { value: "down", ts: ago(1) },
        authenticated: { value: "no", ts: ago(1) },
        rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      }),
    );
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "untried"],
      ["authenticated", "held"],
    ]);
    expect(rungHint(rungs[1])).toMatch(/community/i);
  });
  // Nothing is sent while a refusal holds, so the ping is what notices the
  // component leaving, and the rung says so (ADR-4062).
  it.each([
    ["snmp", "authenticated", "fail"],
    ["udp", "responsive", "held"],
  ] as const)("says ping stopped answering on a held %s endpoint", (transport, rung, status) => {
    const e = (value: string, reason: string) =>
      ladder(ep({ transport, layers: [ping(value === "up")], responsive: { value, reason, ts: ago(1) }, rejection: { rung, class: "auth", ts: ago(60_000) } }))[1];
    const lost = e("down", "held: auth since 2026-10-23T11:00:00Z, and ping stopped answering at 2026-10-23T11:58:00Z");
    expect(lost.status).toBe(status);
    expect(rungHint(lost)).toMatch(/ping stopped answering/i);
    expect(rungHint(e("up", "held: auth since 2026-10-23T11:00:00Z"))).not.toMatch(/ping stopped answering/i);
  });
  it("shows the login rung a gate holds even before an auth verdict landed", () => {
    const rungs = ladder(ep({ responsive: { value: "up", ts: ago(1) }, rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" } }));
    expect(rungs.at(-1)).toMatchObject({ key: "authenticated", status: "held" });
  });
  it("invents no login rung for a session that has no login, whatever its gate", () => {
    const rungs = ladder(ep({ transport: "tcp", layers: [ping(true), port(true)], session: { state: "rejected", ts: ago(1_000) }, rejection: { rung: "responsive", class: "protocol", ts: "2026-10-23T11:58:00.000Z" } }));
    expect(rungs.map((r) => [r.key, r.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "held"],
    ]);
  });
  it("reads an icmp endpoint's ping as its gate, not as information", () => {
    expect(ladder(ep({ transport: "icmp", layers: [ping(true)] })).map((r) => [r.key, r.status, r.role])).toEqual([["reachable", "pass", "gate"]]);
  });
  it("teaches each rung in its hint, the informational ping included", () => {
    const [reach, resp] = ladder(ep({ layers: [ping(false), port(true)] }));
    expect(rungHint(reach)).toMatch(/informational/i);
    expect(rungHint(reach)).toMatch(/did not answer/i);
    expect(rungHint(resp)).toMatch(/gate/i);
    expect(rungHint(resp)).toMatch(/request answered/i);
  });
});

describe("retry", () => {
  beforeEach(() => vi.restoreAllMocks());

  it("posts :retry through the generated client, by the endpoint's id", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify(marked({ id: uuidFor("ep-1"), name: "telnet", transport: "telnet" })), { status: 200, headers: { "Content-Type": "application/json" } }),
    );
    await retryEndpoint(uuidFor("ep-1"));
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain(`/api/v1/endpoints/${uuidFor("ep-1")}:retry`);
  });

  // A retry is in hand until the session moves or the wait runs out, so a
  // outpost that never answers does not keep Retry spinning forever.
  it("holds a retry until the session moves or the wait runs out", () => {
    const pending = { ts: ago(30_000), at: now - 1_000 };
    expect(retryWaiting(pending, ago(30_000), now)).toBe(true);
    expect(retryWaiting(pending, ago(500), now)).toBe(false);
    expect(retryWaiting({ ...pending, at: now - RETRY_WAIT_MS - 1 }, ago(30_000), now)).toBe(false);
    expect(retryWaiting(null, ago(30_000), now)).toBe(false);
  });

  it("names the permission a caller lacks, and refuses nothing for one who holds it", () => {
    expect(retryRefusal({ permissions: ["*:read"] } as never)).toMatch(/endpoint:retry/);
    expect(retryRefusal({ permissions: ["endpoint:retry"] } as never)).toBeNull();
  });
});

// A refusal of a changed key (#1078): the gate carries both keys as data, so
// the console names them and trusts the exact offered one without reading the
// reason. Half a pair, or a refusal that is not about a key, is no evidence.
describe("keyRefusal", () => {
  const pinned = "SHA256:" + "A".repeat(43);
  const offered = "SHA256:" + "B".repeat(43);
  it("reads both keys and the class off the gate, never the reason", () => {
    const e = ep({
      session: { state: "rejected", ts: ago(1_000), reason: "host-key: the host key changed: pinned SHA256:xxx, offered SHA256:yyy" },
      rejection: { rung: "responsive", class: "host-key", ts: "2026-10-23T11:58:00.000Z", pinned_key: pinned, offered_key: offered },
    });
    expect(keyRefusal(e)).toEqual({ class: "host-key", pinned, offered });
  });
  it("is null without both keys, or without a gate", () => {
    expect(keyRefusal(ep({ rejection: { rung: "responsive", class: "host-key", ts: "2026-10-23T11:58:00.000Z", offered_key: offered } }))).toBeNull();
    expect(keyRefusal(ep({ rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" } }))).toBeNull();
    expect(keyRefusal(ep({}))).toBeNull();
  });
  it("names the key by its class, so a certificate's pinned key reads as one", () => {
    expect(keyNoun("host-key")).toBe("host key");
    expect(keyNoun("certificate")).toBe("certificate key");
    expect(keyNoun("something-new")).toBe("key");
  });
  it("teaches the three ways a key changes, each with its own hint", () => {
    expect(KEY_CHANGE_CAUSES.map((c) => c.label)).toEqual(["Reinstalled", "Hardware swapped", "Man in the middle"]);
    for (const c of KEY_CHANGE_CAUSES) expect(c.hint.length).toBeGreaterThan(20);
  });
});

describe("trustOfferedKey", () => {
  beforeEach(() => vi.restoreAllMocks());

  it("posts :retry with the exact key it is given as host_key", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify(marked({ id: uuidFor("ep-1"), name: "ssh", transport: "ssh" })), { status: 200, headers: { "Content-Type": "application/json" } }),
    );
    const key = "SHA256:" + "B".repeat(43);
    await trustOfferedKey(uuidFor("ep-1"), key);
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain(`/api/v1/endpoints/${uuidFor("ep-1")}:retry`);
    expect(await req.json()).toEqual({ host_key: key });
  });

  it("throws the server's refusal, so the confirm can say why", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ title: "Conflict", status: 409, detail: "the component now offers SHA256:zzz" }), { status: 409, headers: { "Content-Type": "application/problem+json" } }),
    );
    await expect(trustOfferedKey(uuidFor("ep-1"), "SHA256:" + "B".repeat(43))).rejects.toMatchObject({ detail: expect.stringMatching(/now offers/) });
  });

  it("names the permission a caller lacks", () => {
    expect(trustRefusal({ permissions: ["*:read"] } as never)).toMatch(/endpoint:retry/);
    expect(trustRefusal({ permissions: ["endpoint:retry"] } as never)).toBeNull();
  });
});

describe("a silent datagram rung (#2296)", () => {
  const ep = (transport: string) =>
    ({ endpoint: "e", transport, reachability: { value: "down", ts: "2026-01-01T00:00:00Z" }, responsive: { value: "down", ts: "2026-01-01T00:00:00Z" }, layers: [], history: [] }) as unknown as Parameters<typeof ladder>[0];
  it("says no answer and lists the causes for snmp and udp", () => {
    for (const t of ["snmp", "udp"]) {
      const hint = rungHint(ladder(ep(t))[1]);
      expect(hint).toMatch(/no answer/i);
      expect(hint).toMatch(/community/i);
      expect(hint).toMatch(/filtered/i);
    }
  });
  it("leaves a tcp connect's hint unchanged", () => {
    expect(rungHint(ladder(ep("tcp"))[1])).not.toMatch(/no answer/i);
  });
});

describe("a closed datagram port (#2567)", () => {
  const withReason = (transport: string, reason?: string) =>
    ({ endpoint: "e", transport, reachability: { value: "down", ts: "2026-01-01T00:00:00Z" }, responsive: { value: "down", ts: "2026-01-01T00:00:00Z", ...(reason ? { reason } : {}) }, layers: [], history: [] }) as unknown as Parameters<typeof ladder>[0];
  it("reads the affirmative port closed for a refused reason, never no answer", () => {
    for (const t of ["snmp", "udp"]) {
      const iface = withReason(t, "refused");
      expect(silentDatagram(iface)).toBe(false);
      expect(portClosedDatagram(iface)).toBe(true);
      const hint = rungHint(ladder(iface)[1]);
      expect(hint).toMatch(/port closed/i);
      expect(hint).not.toMatch(/no answer/i);
    }
  });
  it("keeps a timeout, and a reading with no stored reason, as no answer", () => {
    for (const reason of ["timeout", undefined]) {
      const iface = withReason("udp", reason);
      expect(silentDatagram(iface)).toBe(true);
      expect(portClosedDatagram(iface)).toBe(false);
      expect(rungHint(ladder(iface)[1])).toMatch(/no answer/i);
    }
  });
  it("is never a tcp endpoint's reading", () => {
    expect(portClosedDatagram(withReason("tcp", "refused"))).toBe(false);
  });
});

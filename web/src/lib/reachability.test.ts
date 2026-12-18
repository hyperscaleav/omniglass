import { describe, it, expect } from "vitest";
import { uuidFor } from "./testids";
import {
  reachWord,
  endpointWord,
  lastSeenAt,
  segments,
  uptime,
  reason,
  layerWord,
  requestRung,
  pendingNotice,
  upstreamHolds,
  distantHolders,
  type Reachability,
  STALENESS_WINDOW_MS,
  type ReachEndpoint,
} from "./reachability";

const now = Date.parse("2026-07-07T12:00:00Z");
const ago = (ms: number) => new Date(now - ms).toISOString();

describe("reachWord", () => {
  it("is responding for a fresh up state", () => {
    expect(reachWord({ value: "up", ts: ago(10_000) }, now)).toBe("responding");
  });
  it("is down for a fresh down state", () => {
    expect(reachWord({ value: "down", ts: ago(10_000) }, now)).toBe("down");
  });
  it("is stale for a state older than the staleness window", () => {
    expect(reachWord({ value: "up", ts: ago(STALENESS_WINDOW_MS + 1_000) }, now)).toBe("stale");
  });
  it("is unknown when there is no state", () => {
    expect(reachWord(null, now)).toBe("unknown");
  });
});

// The state is stored on change only, so its ts is the last TRANSITION.
// An endpoint's freshness is the server's own stamp, last_seen: when ingest
// last landed a batch it delivered, whatever the batch carried and whatever
// time an outpost wrote on its samples (#931, #933).
describe("an endpoint's freshness is the server's last_seen (#931, #933)", () => {
  const ep = (over: Partial<ReachEndpoint>): ReachEndpoint =>
    ({ endpoint: "tcp", transport: "tcp", reachability: null, layers: [], history: [], ...over }) as ReachEndpoint;
  const layer = (msAgo: number) => ({ layer: "port", check: "tcp-open", value: "open", ts: ago(msAgo) });

  it("ages an old transition by last_seen, not the transition", () => {
    const e = ep({ reachability: { value: "up", ts: ago(21 * 60_000) }, last_seen: ago(5_000) });
    expect(lastSeenAt(e)).toBe(ago(5_000));
    expect(endpointWord(e, now)).toBe("responding");
  });
  it("keeps a down state's word while it is fresh", () => {
    expect(endpointWord(ep({ reachability: { value: "down", ts: ago(400_000) }, last_seen: ago(2_000) }), now)).toBe("down");
  });
  it("is stale once last_seen is past the window, however new an outpost dated its samples", () => {
    const e = ep({ reachability: { value: "up", ts: ago(-3_600_000) }, layers: [layer(-3_600_000)], last_seen: ago(STALENESS_WINDOW_MS + 1_000) });
    expect(lastSeenAt(e)).toBe(ago(STALENESS_WINDOW_MS + 1_000));
    expect(endpointWord(e, now)).toBe("stale");
  });
  it("falls back to the state's own time before any stamp, which can only read older", () => {
    expect(endpointWord(ep({ reachability: { value: "up", ts: ago(900_000) } }), now)).toBe("stale");
  });
  it("is unknown with no state, and has no time with no stamp", () => {
    expect(endpointWord(ep({ last_seen: ago(1_000) }), now)).toBe("unknown");
    expect(lastSeenAt(ep({}))).toBeNull();
  });
});

describe("segments and uptime", () => {
  it("weights each transition by its duration", () => {
    const history = [
      { ts: ago(100_000), value: "up" }, // up for 60s (100k -> 40k)
      { ts: ago(40_000), value: "down" }, // down for 40s (40k -> now)
    ];
    const segs = segments(history, { value: "down", ts: ago(40_000) }, now);
    expect(segs.map((s) => s.value)).toEqual(["up", "down"]);
    // up ~60%, down ~40%
    expect(segs[0].weight).toBeGreaterThan(segs[1].weight);
    expect(uptime(history, null, now)).toBe(60);
  });
  it("fills the strip with the current state when there is no history", () => {
    const segs = segments([], { value: "up", ts: ago(5_000) }, now);
    expect(segs).toEqual([{ value: "up", weight: 1 }]);
    expect(uptime([], { value: "up", ts: ago(5_000) }, now)).toBe(100);
  });
  it("returns an empty strip when there is neither history nor state", () => {
    expect(segments([], null, now)).toEqual([]);
    expect(uptime([], null, now)).toBeNull();
  });
});

describe("reason", () => {
  const base: ReachEndpoint = {
    endpoint: "disp-1-tcp",
    transport: "tcp",
    reachability: { value: "down", ts: ago(5_000) },
    layers: [],
    history: [],
  };
  it("explains ping-up port-down as a live box with a dead service", () => {
    const iface: ReachEndpoint = {
      ...base,
      layers: [
        { layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) },
        { layer: "port", check: "tcp-open", value: "closed", ts: ago(5_000) },
      ],
    };
    expect(reason(iface, now)).toMatch(/service down, box up/i);
  });
  it("explains ping-down as unreachable", () => {
    const iface: ReachEndpoint = {
      ...base,
      layers: [{ layer: "ping", check: "icmp-reachable", value: "down", ts: ago(5_000) }],
    };
    expect(reason(iface, now)).toMatch(/unreachable/i);
  });
  // The server's address guard (#3513) refuses to dial an unsafe address and
  // serves its sentence as the endpoint's reason: show it as written.
  it("shows the server's sentence when its guard refused the address", () => {
    const sentence = "the server does not connect to loopback addresses (127.0.0.1)";
    expect(reason({ ...base, collected_by: "server", reason: sentence }, now)).toBe(sentence);
  });
  it("reads as before when the endpoint has no guard reason", () => {
    const iface: ReachEndpoint = {
      ...base,
      layers: [{ layer: "ping", check: "icmp-reachable", value: "down", ts: ago(5_000) }],
    };
    const before = reason(iface, now);
    expect(before).toMatch(/unreachable/i);
    // A probe's bare word (refused, timeout) is not a sentence to show.
    expect(reason({ ...iface, reason: "timeout" }, now)).toBe(before);
  });
  it("shows no guard reason while the endpoint is not down", () => {
    expect(reason({ ...base, reachability: { value: "up", ts: ago(5_000) }, reason: "the server does not connect to loopback addresses (127.0.0.1)" }, now)).toBe("");
  });
  it("is empty when the interface is not down", () => {
    expect(reason({ ...base, reachability: { value: "up", ts: ago(5_000) } }, now)).toBe("");
  });
  // A udp endpoint has no port to open (#1037): its transport rung is the
  // driver's request answered, so ping-up request-unanswered names that.
  it("explains a ping-up endpoint whose request goes unanswered", () => {
    const iface: ReachEndpoint = {
      ...base,
      endpoint: "udp",
      transport: "udp",
      responsive: { value: "down", ts: ago(5_000) },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) }],
    };
    expect(reason(iface, now)).toMatch(/request goes unanswered/i);
    expect(reason(iface, now)).toMatch(/cannot be detected/i);
  });
  // The reason the rung stored tells a closed port from silence (#2567).
  it("explains a refused datagram port as closed, not as an unanswered request", () => {
    for (const transport of ["udp", "snmp"]) {
      const iface: ReachEndpoint = {
        ...base,
        endpoint: transport,
        transport,
        responsive: { value: "down", ts: ago(5_000), reason: "refused" },
        layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) }],
      };
      expect(reason(iface, now)).toMatch(/port is closed/i);
      expect(reason(iface, now)).not.toMatch(/unanswered|does not answer/i);
    }
  });
  // An snmp endpoint's rung is a get (#821): the why names the get and the
  // v2c limit, never a control port.
  it("explains a ping-up snmp endpoint whose get goes unanswered", () => {
    const iface: ReachEndpoint = {
      ...base,
      endpoint: "snmp",
      transport: "snmp",
      responsive: { value: "down", ts: ago(5_000) },
      layers: [
        { layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) },
        { layer: "request", check: "endpoint-responsive", value: "down", ts: ago(5_000) },
      ],
    };
    const why = reason(iface, now);
    expect(why).toMatch(/get/i);
    expect(why).toMatch(/community/i);
    expect(why).not.toMatch(/port/i);
  });
  // Beneath snmp's auth gate the get is not sent (#821): the why names the
  // refusal and the way out, never silence.
  it("explains an snmp endpoint gated at the session rung as refused", () => {
    const iface: ReachEndpoint = {
      ...base,
      endpoint: "snmp",
      transport: "snmp",
      responsive: { value: "down", ts: ago(5_000) },
      rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      layers: [
        { layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) },
        { layer: "request", check: "endpoint-responsive", value: "down", ts: ago(5_000) },
      ],
    };
    expect(reason(iface, now)).toMatch(/refused/i);
    expect(reason(iface, now)).not.toMatch(/does not answer/i);
  });
  // A gated udp endpoint's request was answered with a refusal retrying
  // cannot fix, and the outpost sends nothing more (review of #1037, finding 5):
  // the why says that, never "unanswered".
  it("explains a gated request rung as refused, not unanswered", () => {
    const iface: ReachEndpoint = {
      ...base,
      endpoint: "udp",
      transport: "udp",
      responsive: { value: "down", ts: ago(5_000) },
      rejection: { rung: "responsive", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(5_000) }],
    };
    expect(reason(iface, now)).not.toMatch(/unanswered/i);
    expect(reason(iface, now)).toMatch(/refused/i);
    expect(reason(iface, now)).toMatch(/retry/i);
  });
});

describe("layerWord", () => {
  it("renders open/closed for the port layer", () => {
    expect(layerWord({ layer: "port", check: "tcp-open", value: "open", ts: ago(0) })).toBe("open");
    expect(layerWord({ layer: "port", check: "tcp-open", value: "closed", ts: ago(0) })).toBe("closed");
  });
  it("renders up/down for the ping layer", () => {
    expect(layerWord({ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(0) })).toBe("up");
    expect(layerWord({ layer: "ping", check: "icmp-reachable", value: "down", ts: ago(0) })).toBe("down");
  });
});

describe("requestRung", () => {
  const ping = { layer: "ping", check: "icmp-reachable", value: "up", ts: ago(0) };
  const port = { layer: "port", check: "tcp-open", value: "open", ts: ago(0) };
  const base: ReachEndpoint = { endpoint: "udp", transport: "udp", reachability: { value: "up", ts: ago(0) }, layers: [ping], history: [] };
  it("is the responsive rung where there is no port to open", () => {
    expect(requestRung({ ...base, responsive: { value: "up", ts: ago(0) } })).toBe(true);
    expect(requestRung({ ...base, responsive: { value: "down", ts: ago(0) } })).toBe(false);
  });
  it("reads the request layer the read serves first", () => {
    const layer = { layer: "request", check: "endpoint-responsive", value: "down", ts: ago(0) };
    expect(requestRung({ ...base, layers: [ping, layer], responsive: { value: "up", ts: ago(0) } })).toBe(false);
  });
  it("is undefined beside a port, before the rung lands, and for icmp", () => {
    expect(requestRung({ ...base, transport: "tls", layers: [ping, port], responsive: { value: "up", ts: ago(0) } })).toBeUndefined();
    expect(requestRung(base)).toBeUndefined();
    expect(requestRung({ ...base, transport: "icmp", responsive: { value: "up", ts: ago(0) } })).toBeUndefined();
  });
});

describe("pendingNotice", () => {
  const ep = (over: Partial<ReachEndpoint>): ReachEndpoint =>
    ({ endpoint: "tcp", transport: "tcp", reachability: null, layers: [], history: [], ...over }) as ReachEndpoint;

  it("sends an endpoint no outpost probes to the outpost list", () => {
    const n = pendingNotice(ep({ pending: "no-outpost" }));
    expect(n?.text).toMatch(/no outpost is assigned/i);
    expect(n?.href).toBe("/outposts");
  });
  it("sends an endpoint awaiting its first probe to its outpost's blade", () => {
    const n = pendingNotice(ep({ pending: "awaiting-probe", outpost: "edge 1" }));
    expect(n?.text).toContain("edge 1");
    expect(n?.href).toBe("/outposts?open=edge+1");
  });
  it("says nothing of a row with a state or no reason", () => {
    expect(pendingNotice(ep({}))).toBeNull();
    expect(pendingNotice(ep({ reachability: { value: "up", ts: ago(1000) } }))).toBeNull();
  });
});

describe("upstreamHolds", () => {
  it("collects the sources of upstream gate reasons only", () => {
    const reach = {
      component: "x",
      endpoints: [
        { gate_reasons: [{ kind: "unreachable", source: "t", since: "" }, { kind: "upstream", source: "u1", since: "", component: "switch-1" }] },
        { gate_reasons: null },
      ],
    } as unknown as Reachability;
    expect([...upstreamHolds(reach)]).toEqual([["u1", "switch-1"]]);
    expect(upstreamHolds(undefined).size).toBe(0);
  });

  it("keeps a hold whose holder the reader may not open, unnamed (#3040)", () => {
    const reach = { component: "x", endpoints: [{ gate_reasons: [{ kind: "upstream", source: "", since: "" }] }] } as unknown as Reachability;
    expect([...upstreamHolds(reach)]).toEqual([["", ""]]);
    const held = distantHolders(upstreamHolds(reach), [{ upstream_id: uuidFor("sw") }]);
    expect(held.map((h) => [h.id, h.name])).toEqual([["", ""]]);
  });
});

describe("distantHolders", () => {
  it("names a holder that is not a direct upstream (the root of a chain)", () => {
    const core = uuidFor("core");
    const sw = uuidFor("sw");
    const holds = new Map([[core, "core-switch"], [sw, "switch-1"]]);
    expect(distantHolders(holds, [{ upstream_id: sw }])).toEqual([{ id: core, name: "core-switch" }]);
    expect(distantHolders(new Map(), [])).toEqual([]);
  });
});

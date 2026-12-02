import { describe, expect, it } from "vitest";
import { collectionState, dotHealth, identityRows, instanceName, leafAlarmSince, runningDrivers, membershipRows, probeRows, spreadSummary, vitalRows, vitalValueText } from "./component_leaf";
import type { FleetView } from "./fleet";
import type { Outpost } from "./outposts";
import type { ReachEndpoint } from "./reachability";
import { uuidFor } from "./testids";
import { SEEDED_LEVELS } from "./testseverity";

// The component leaf's derivations (#637). The collection card's one job is
// the distinction the issue states plainly: a healthy outpost with a stale
// sample means the component or the path, not collection, which is why outposts do
// not need a zoom of their own.

const now = Date.parse("2026-08-15T12:00:00Z");
const iso = (secondsAgo: number) => new Date(now - secondsAgo * 1000).toISOString();

const iface = (reachability: { value: string; ts: string } | null, outpost?: string): ReachEndpoint =>
  ({ endpoint: "ssh", transport: "ssh", outpost, reachability, layers: [], history: [] }) as unknown as ReachEndpoint;

const outpost = (heartbeatSecondsAgo: number | null): Outpost =>
  ({ name: "edge-1", enrolled: true, last_heartbeat_at: heartbeatSecondsAgo === null ? undefined : iso(heartbeatSecondsAgo), tags: {} }) as Outpost;

describe("collectionState: silence over a datagram transport (#2296)", () => {
  const down = (transport: string): ReachEndpoint =>
    ({ endpoint: "e", transport, outpost: "edge-1", reachability: { value: "down", ts: iso(10) }, responsive: { value: "down", ts: iso(10) }, layers: [], history: [] }) as unknown as ReachEndpoint;
  it("a silent snmp or udp rung reads no answer, not down", () => {
    expect(collectionState(down("snmp"), outpost(5), now).kind).toBe("no-answer");
    expect(collectionState(down("udp"), outpost(5), now).kind).toBe("no-answer");
  });
  it("a refused datagram port reads port closed, a timeout still reads no answer (#2567)", () => {
    const refused = (transport: string, reason?: string): ReachEndpoint =>
      ({ ...down(transport), responsive: { value: "down", ts: iso(10), reason } }) as unknown as ReachEndpoint;
    expect(collectionState(refused("snmp", "refused"), outpost(5), now).kind).toBe("port-closed");
    expect(collectionState(refused("udp", "refused"), outpost(5), now).kind).toBe("port-closed");
    expect(collectionState(refused("udp", "timeout"), outpost(5), now).kind).toBe("no-answer");
    expect(collectionState(refused("snmp"), outpost(5), now).kind).toBe("no-answer");
  });
  it("a timed-out tcp connect still reads down", () => {
    expect(collectionState(down("tcp"), outpost(5), now).kind).toBe("down");
  });
});

describe("collectionState", () => {
  // A push endpoint (#1024) is never down for silence: no outpost collects it,
  // so neither a missing outpost nor an old last heard reads as offline or stale.
  it("a push endpoint listens, however long it has been silent", () => {
    const hook = { endpoint: "webhook", transport: "webhook", reachability: null, layers: [], history: [], last_seen: iso(86_400),
      webhook: { path: "/webhooks/x", scheme: "hmac", signed: true } } as unknown as ReachEndpoint;
    expect(collectionState(hook, undefined, now).kind).toBe("listening");
    expect(collectionState({ ...hook, last_seen: undefined }, undefined, now).kind).toBe("listening");
  });

  it("a fresh up health under a live outpost is collecting", () => {
    expect(collectionState(iface({ value: "up", ts: iso(10) }, "edge-1"), outpost(5), now).kind).toBe("collecting");
  });

  it("a stale sample under a LIVE outpost blames the component or the path, never collection", () => {
    const s = collectionState(iface({ value: "up", ts: iso(600) }, "edge-1"), outpost(5), now);
    expect(s.kind).toBe("component-or-path");
  });

  it("a stale sample under a dead outpost blames the outpost", () => {
    const s = collectionState(iface({ value: "up", ts: iso(600) }, "edge-1"), outpost(600), now);
    expect(s.kind).toBe("outpost-offline");
  });

  it("a fresh down health is the component answering badly, not a collection fault", () => {
    expect(collectionState(iface({ value: "down", ts: iso(10) }, "edge-1"), outpost(5), now).kind).toBe("down");
  });

  // An endpoint still answering reads collecting however long ago it last
  // changed state: the transition is old, the server's last-seen stamp is
  // not (#931).
  it("an old transition with a fresh last_seen is collecting", () => {
    const e = { ...iface({ value: "up", ts: iso(1260) }, "edge-1"), last_seen: iso(5) } as ReachEndpoint;
    expect(collectionState(e, outpost(5), now).kind).toBe("collecting");
  });

  // A driver endpoint never gets a reachability health; the batches its
  // task delivers (uptime, say) are what say it is collecting (#933).
  it("a driver endpoint with a fresh sample and no health is collecting", () => {
    const e = { ...iface(null, "edge-1"), last_seen: iso(5) } as ReachEndpoint;
    expect(collectionState(e, outpost(5), now).kind).toBe("collecting");
  });

  it("a driver endpoint whose samples stopped blames the component or the path", () => {
    const e = { ...iface(null, "edge-1"), last_seen: iso(600) } as ReachEndpoint;
    expect(collectionState(e, outpost(5), now).kind).toBe("component-or-path");
  });

  it("no health yet is unknown", () => {
    expect(collectionState(iface(null, "edge-1"), outpost(5), now).kind).toBe("unknown");
  });

  // #1454: no outpost at all is not an offline outpost. An endpoint nothing collects
  // has no outpost to be down; "outpost offline" there blames hardware that does not
  // exist, and the fix is enrolling one, not waiting for it.
  it("no outpost is its own state, never outpost-offline", () => {
    expect(collectionState(iface(null), undefined, now).kind).toBe("no-outpost");
    expect(collectionState({ ...iface(null), last_seen: iso(600) } as ReachEndpoint, undefined, now).kind).toBe("no-outpost");
  });
  it("an outpost that exists and is not up is still outpost-offline", () => {
    expect(collectionState(iface(null, "edge-1"), outpost(600), now).kind).toBe("outpost-offline");
    expect(collectionState(iface(null, "edge-1"), outpost(null), now).kind).toBe("outpost-offline");
  });

  // A held session (#1059): the probes keep delivering while it is refused or
  // gone, so freshness alone would read collecting beside a session that
  // polls nothing. A rejected session stops polls; a down one fails them.
  const held = (state: "up" | "down" | "rejected") =>
    ({ ...iface({ value: "up", ts: iso(10) }, "edge-1"), last_seen: iso(3), session: { state, ts: iso(30) } }) as ReachEndpoint;
  it("a rejected session stops collection, however fresh the probes", () => {
    expect(collectionState(held("rejected"), outpost(5), now).kind).toBe("rejected");
  });
  it("a down session fails collection, however fresh the probes", () => {
    expect(collectionState(held("down"), outpost(5), now).kind).toBe("session-down");
  });
  it("an up session collects", () => {
    expect(collectionState(held("up"), outpost(5), now).kind).toBe("collecting");
  });

  // #1110: a gate the reachability probe set, on an endpoint holding no
  // session, stops the polls beneath it too (a stateless poll is sent at the
  // transport rung, an snmp one at the session rung, since every get carries
  // the community), so the card says polls stopped, not that the component
  // reported down. A login refused on a transport whose polls carry no
  // credential holds no poll, and the card keeps reading the health.
  const gated = (transport: string, rung: "responsive" | "authenticated") =>
    ({ ...iface({ value: "down", ts: iso(10) }, "edge-1"), transport, last_seen: iso(3), rejection: { rung, class: "auth", ts: iso(30) } }) as ReachEndpoint;
  // An http or https poll carries its driver's credential (#902), so a
  // refused credential holds the polls as an snmp community's refusal does,
  // and an https certificate gate holds them at the transport rung.
  it.each([
    ["snmp", "authenticated"],
    ["udp", "responsive"],
    ["tls", "responsive"],
    ["http", "authenticated"],
    ["https", "authenticated"],
    ["https", "responsive"],
  ] as const)("a %s probe's gate at the %s rung stops collection", (transport, rung) => {
    expect(collectionState(gated(transport, rung), outpost(5), now).kind).toBe("rejected");
  });
  it("an ssh probe's refused credential holds no poll: the health still reads", () => {
    expect(collectionState(gated("ssh", "authenticated"), outpost(5), now).kind).toBe("down");
  });
  // The outpost holds a stateless poll only where no session is held: a held
  // session's polls ride it, so a probe's gate beside an up session (a tls
  // certificate that expired under a long-lived connection) stops nothing,
  // and beside a down one the polls are tried and failing.
  it("a probe's gate beside a held session leaves its polls to the session", () => {
    const up = { ...gated("tls", "responsive"), reachability: { value: "up", ts: iso(10) }, session: { state: "up", ts: iso(30) } } as ReachEndpoint;
    expect(collectionState(up, outpost(5), now).kind).toBe("collecting");
    const down = { ...gated("tls", "responsive"), session: { state: "down", ts: iso(30) } } as ReachEndpoint;
    expect(collectionState(down, outpost(5), now).kind).toBe("session-down");
  });
  it("an outpost that stopped heartbeating still reads offline, whatever the session last said", () => {
    const e = { ...held("rejected"), last_seen: iso(600) } as ReachEndpoint;
    expect(collectionState(e, outpost(600), now).kind).toBe("outpost-offline");
  });
});

const view: FleetView = {
  locations: [
    { id: uuidFor("cl-l-huddle"), name: "huddle", label: "Huddle Room", location_type: "room", parent: null, health: "healthy" },
    { id: uuidFor("cl-l-201"), name: "class-201", label: "Class 201", location_type: "room", parent: null, health: "healthy" },
  ],
  systems: [
    // A system named for its room, the commonest naming in the field: the
    // room would only repeat the label, so the row carries no where.
    { id: uuidFor("cl-s-huddle"), name: "huddle", label: "Huddle Room", location: uuidFor("cl-l-huddle"), health: "healthy", dots: [] },
    { id: uuidFor("cl-s-201"), name: "meeting", label: "Meeting Room", location: uuidFor("cl-l-201"), health: "healthy", dots: [] },
    { id: uuidFor("cl-s-a"), name: "boardroom", label: "Boardroom A System", location: null, health: "healthy", dots: [] },
    { id: uuidFor("cl-s-b"), name: "overflow", label: "Overflow", location: null, health: "healthy", dots: [] },
    // A second system sharing the name of the first: the bare name is
    // ambiguous, so no uuid resolves for it.
    { id: uuidFor("cl-s-a2"), name: "twin", label: "Twin 1", location: null, health: "healthy", dots: [] },
    { id: uuidFor("cl-s-a3"), name: "twin", label: "Twin 2", location: null, health: "healthy", dots: [] },
  ],
} as unknown as FleetView;

describe("membershipRows", () => {
  it("marks the primary and resolves a unique system name to its uuid for the drill", () => {
    const rows = membershipRows(
      [
        { component: "bar-1", system: "boardroom", primary: true, system_count: 2 },
        { component: "bar-1", system: "overflow", primary: false, system_count: 2 },
      ] as never,
      view,
    );
    expect(rows[0]).toMatchObject({ system: "boardroom", primary: true, systemId: uuidFor("cl-s-a"), label: "Boardroom A System" });
    expect(rows[1].primary).toBe(false);
  });

  it("resolves two same-named systems by their uuids when the wire carries them", () => {
    const rows = membershipRows(
      [
        { component: "x", system: "twin", system_id: uuidFor("cl-s-a2"), primary: true, system_count: 2 },
        { component: "x", system: "twin", system_id: uuidFor("cl-s-a3"), primary: false, system_count: 2 },
      ] as never,
      view,
    );
    expect(rows.map((r) => r.label)).toEqual(["Twin 1", "Twin 2"]);
    // Neither twin is placed in this fixture, so no room to tell them apart by.
    expect(rows.map((r) => r.where)).toEqual([undefined, undefined]);
    expect(rows.map((r) => r.systemId)).toEqual([uuidFor("cl-s-a2"), uuidFor("cl-s-a3")]);
  });

  it("names the room beside a system, unless the room would only repeat the system's label", () => {
    const rows = membershipRows(
      [
        { component: "x", system: "meeting", system_id: uuidFor("cl-s-201"), primary: true, system_count: 2 },
        { component: "x", system: "huddle", system_id: uuidFor("cl-s-huddle"), primary: false, system_count: 2 },
      ] as never,
      view,
    );
    expect(rows[0]).toMatchObject({ label: "Meeting Room", where: "Class 201" });
    expect(rows[1]).toMatchObject({ label: "Huddle Room", where: undefined });
  });

  it("without a uuid on the wire, an ambiguous name stays undrillable rather than guessed", () => {
    const rows = membershipRows([{ component: "x", system: "twin", primary: true, system_count: 1 }] as never, view);
    expect(rows[0].systemId).toBeNull();
    expect(rows[0].label).toBe("twin");
  });
});

describe("the leaf's dispatch facts (#786)", () => {
  it("identityRows keeps only the properties that resolve to a value, label first", () => {
    const rows = identityRows([
      { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true },
      { property_type_name: "firmware-version", value: "2.1.4", is_set: false, from_contract: true },
      { property_type_name: "mac-address", value: null, is_set: false, from_contract: true },
    ] as never);
    expect(rows).toEqual([
      { name: "serial-number", label: "Serial Number", value: "SN-1183" },
      { name: "firmware-version", label: "firmware-version", value: "2.1.4" },
    ]);
  });

  it("identityRows shows what the component reports for a property only observed", () => {
    const rows = identityRows([
      { property_type_name: "video-input", label: "Video Input", is_set: false, from_contract: false, reconciliation: { want: null, told: null, is: "hdmi2", is_instance: "", drift: false } },
      { property_type_name: "firmware-version", value: "2.1.4", is_set: false, from_contract: true, reconciliation: { want: "2.1.4", told: null, is: "2.2.0", is_instance: "", drift: true } },
      { property_type_name: "power-state", is_set: false, from_contract: false, reconciliation: { want: null, told: null, is: null, is_instance: "", drift: false } },
    ] as never);
    expect(rows).toEqual([
      { name: "video-input", label: "Video Input", value: "hdmi2" },
      // A declared value still reads first; its drift is the Configure tab's to show.
      { name: "firmware-version", label: "firmware-version", value: "2.1.4" },
    ]);
  });

  it("identityRows names the calc rule a property's value was derived by (#999, #1018)", () => {
    const rows = identityRows([
      { property_type_name: "busy-flag", label: "Busy", value: true, is_set: false, from_contract: false, source_rule: "busy", source_rule_id: "11111111-1111-7111-8111-111111111111" },
    ] as never);
    expect(rows).toEqual([{ name: "busy-flag", label: "Busy", value: true, sourceRule: "busy", sourceRuleId: "11111111-1111-7111-8111-111111111111" }]);
  });

  it("vitalRows keeps only metrics carrying a value and marks the live series", () => {
    const rows = vitalRows([
      { metric_type_name: "icmp-rtt-avg", label: "RTT", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false },
      { metric_type_name: "target-volume", data_type: "float", value: 0.8, is_sampled: false, from_contract: true, required: false },
      { metric_type_name: "mic-gain", data_type: "float", is_sampled: false, from_contract: true, required: false },
      // A calculated value names the calc rule that derived it (#999).
      { metric_type_name: "temp-mean", data_type: "float", value: 21, is_sampled: true, from_contract: false, required: false, source_rule: "room-mean", source_rule_id: "11111111-1111-7111-8111-111111111111" },
    ] as never);
    expect(rows).toEqual([
      { name: "icmp-rtt-avg", label: "RTT", value: 6.1, sampled: true },
      { name: "target-volume", label: "target-volume", value: 0.8, sampled: false },
      { name: "temp-mean", label: "temp-mean", value: 21, sampled: true, sourceRule: "room-mean", sourceRuleId: "11111111-1111-7111-8111-111111111111" },
    ]);
  });

  // #1020: a metric two endpoints collect shows the newest and says which and
  // of how many; a single-instance metric carries no spread and reads as it
  // always did (the test above).
  it("vitalRows carries a multi-instance metric's spread, and none for a single instance", () => {
    const rows = vitalRows([
      {
        metric_type_name: "tcp-connect-time", data_type: "float", value: 4.8, is_sampled: true, from_contract: false, required: false,
        instance: "tcp", instance_count: 2,
        instances: [{ instance: "tcp", value: 4.8, ts: "2026-10-28T10:00:02Z", endpoint: true }, { instance: "http", value: 2.2, ts: "2026-10-28T10:00:01Z", endpoint: true }],
      },
      { metric_type_name: "tcp-connect-time", data_type: "float", value: 1, is_sampled: true, from_contract: false, required: false, instance: "tcp", instance_count: 1 },
    ] as never);
    expect(rows[0].spread).toEqual({
      shown: "tcp", count: 2,
      instances: [{ instance: "tcp", value: 4.8, ts: "2026-10-28T10:00:02Z", endpoint: true }, { instance: "http", value: 2.2, ts: "2026-10-28T10:00:01Z", endpoint: true }],
    });
    expect(rows[1]).toEqual({ name: "tcp-connect-time", label: "tcp-connect-time", value: 1, sampled: true });
  });

  // #2887: the read lists missing and ended table rows beside the live ones;
  // the card's spread is the live series alone, until the instance table
  // (#2889) shows the rest.
  // Two endpoints observe one instance (ADR-2877): one instance, two
  // observers. The row spreads over the observers, naming the one shown.
  it("vitalRows spreads over the observers of a key's one instance", () => {
    const rows = vitalRows([
      {
        metric_type_name: "volume", data_type: "float", from_contract: true, required: false, is_sampled: true, value: 0.5, metric_type_id: "m",
        instance: "", source: "wss", instance_count: 1, missing_count: 0,
        observers: [{ instance: "", source: "wss", value: 0.5, ts: "2026-10-28T10:00:02Z", endpoint: true }, { instance: "", source: "https", value: 0.4, ts: "2026-10-28T10:00:01Z", endpoint: true }],
      },
    ]);
    expect(rows[0].spread).toEqual({
      shown: "wss",
      count: 2,
      instances: [{ instance: "wss", value: 0.5, ts: "2026-10-28T10:00:02Z", endpoint: true }, { instance: "https", value: 0.4, ts: "2026-10-28T10:00:01Z", endpoint: true }],
    });
    expect(spreadSummary(rows[0].spread!)).toBe("latest of 2 endpoints (wss)");
  });

  it("vitalRows spreads over the live instances alone", () => {
    const rows = vitalRows([
      {
        metric_type_name: "fan-speed", data_type: "float", value: 1210, is_sampled: true, from_contract: false, required: false,
        instance: "p1", instance_count: 2, missing_count: 1,
        instances: [
          { instance: "p1", value: 1210, ts: "2026-11-29T10:00:02Z", endpoint: false, presence: "live" },
          { instance: "p2", value: 1100, ts: "2026-11-29T10:00:01Z", endpoint: false, presence: "live" },
          { instance: "p3", value: 1400, ts: "2026-11-29T09:00:00Z", endpoint: false, presence: "missing" },
          { instance: "p4", value: 900, ts: "2026-11-20T09:00:00Z", endpoint: false, presence: "ended" },
        ],
      },
    ] as never);
    expect(rows[0].spread?.count).toBe(2);
    expect(rows[0].spread?.instances.map((i) => i.instance)).toEqual(["p1", "p2"]);
  });

  // #1550: the read carries the metric type's unit and the row passes it on,
  // so a bare number never reaches the card without it.
  it("vitalRows carries a metric's unit, and none when the type names none", () => {
    const rows = vitalRows([
      { metric_type_name: "uptime", label: "Uptime", data_type: "float", unit: "s", value: 306, is_sampled: true, from_contract: false, required: false },
      { metric_type_name: "poll-count", data_type: "int", value: 4, is_sampled: true, from_contract: false, required: false },
    ] as never);
    expect(rows[0].unit).toBe("s");
    expect(rows[1]).toEqual({ name: "poll-count", label: "poll-count", value: 4, sampled: true });
  });

  it("vitalValueText rounds a float to a sane precision, keeping a whole number whole", () => {
    expect(vitalValueText(0.1527895)).toBe("0.15");
    expect(vitalValueText(306)).toBe("306");
    expect(vitalValueText(6.1)).toBe("6.1");
    expect(vitalValueText(1200.567)).toBe("1200.57");
    expect(vitalValueText(-2.499)).toBe("-2.5");
    expect(vitalValueText(0)).toBe("0");
    // A small value keeps its significant digits rather than rounding to 0.
    expect(vitalValueText(0.00041234)).toBe("0.00041");
    // Not a finite number: shown as it came.
    expect(vitalValueText("up")).toBe("up");
    expect(vitalValueText(NaN)).toBe("NaN");
    expect(vitalValueText(1e21)).toBe("1e+21");
  });

  it("spreadSummary names the instance shown and counts endpoints, or instances when one is no endpoint", () => {
    const two = [{ instance: "tcp", value: 4.8, ts: "", endpoint: true }, { instance: "http", value: 2.2, ts: "", endpoint: true }];
    expect(spreadSummary({ shown: "tcp", count: 2, instances: two })).toBe("latest of 2 endpoints (tcp)");
    const mixed = [{ instance: "", value: 9, ts: "", endpoint: false }, { instance: "tcp", value: 4.8, ts: "", endpoint: true }];
    expect(spreadSummary({ shown: "", count: 2, instances: mixed })).toBe("latest of 2 instances (owner-level)");
    // A push-named instance is live but no endpoint, so the row counts instances.
    const pushed = [{ instance: "port-1", value: 1, ts: "", endpoint: false }, { instance: "port-2", value: 2, ts: "", endpoint: false }];
    expect(spreadSummary({ shown: "port-1", count: 2, instances: pushed })).toBe("latest of 2 instances (port-1)");
    expect(instanceName("http")).toBe("http");
    expect(instanceName("")).toBe("owner-level");
  });

  it("leafAlarmSince answers since-when from the worst ACTIVE alarm, and null when nothing is wrong", () => {
    const now = Date.parse("2026-08-15T17:00:00Z");
    const alarms = [
      { id: "a1", severity: "warning", message: "Fan speed high", raised_at: "2026-08-15T16:00:00Z", active: true },
      { id: "a2", severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z", active: true },
      { id: "a3", severity: "high", message: "Old outage", raised_at: "2026-08-01T00:00:00Z", active: false },
    ] as never;
    const s = leafAlarmSince(alarms, now, SEEDED_LEVELS)!;
    expect(s.message).toBe("No route to host");
    expect(s.ms).toBe(now - Date.parse("2026-08-15T14:20:00Z"));
    expect(leafAlarmSince([{ id: "a3", severity: "high", message: "x", raised_at: "2026-08-01T00:00:00Z", active: false }] as never, now)).toBeNull();
  });

  it("dotHealth reads the component's health off any system's dots", () => {
    const v = {
      locations: [],
      systems: [
        { id: uuidFor("cl-dv-s1"), name: "a", label: "A", location: null, health: "degraded", dots: [{ component: uuidFor("cl-dv-c9"), name: "mic-1", health: "outage", primary: true, shared: false }] },
      ],
    } as never;
    expect(dotHealth(v, uuidFor("cl-dv-c9"))).toBe("outage");
    expect(dotHealth(v, "cX")).toBeNull();
  });
});

// probeRows (#1729): a probe's up/down state is a property since #1595, kept on
// transition only, so the metric lane that Vitals reads never carries it. The
// component's reachability read does: each endpoint's ping and port layers.
describe("probeRows (#1729)", () => {
  const probed = (name: string, layers: { layer: string; check: string; value: string; ts: string }[]): ReachEndpoint =>
    ({ endpoint: name, transport: "https", reachability: null, layers, history: [] }) as unknown as ReachEndpoint;

  it("reads each ICMP and TCP probe's state with its age", () => {
    const rows = probeRows([probed("https", [
      { layer: "ping", check: "icmp-reachable", value: "up", ts: iso(12) },
      { layer: "port", check: "tcp-open", value: "closed", ts: iso(3) },
    ])], new Map([["icmp-reachable", "Ping Answers"], ["tcp-open", "Port Accepts"]]));
    expect(rows).toEqual([
      { key: "https:icmp-reachable", check: "icmp-reachable", label: "Ping Answers", word: "up", up: true, ts: iso(12), endpoint: "https" },
      { key: "https:tcp-open", check: "tcp-open", label: "Port Accepts", word: "closed", up: false, ts: iso(3), endpoint: "https" },
    ]);
  });
  it("takes the label from the catalog, and falls back to the check's name without it", () => {
    const e = probed("https", [{ layer: "ping", check: "icmp-reachable", value: "up", ts: iso(1) }]);
    expect(probeRows([e], new Map([["icmp-reachable", "Whatever The Catalog Says"]]))[0].label).toBe("Whatever The Catalog Says");
    expect(probeRows([e])[0].label).toBe("icmp-reachable");
  });
  it("leaves out the layers that are not probe properties, and an endpoint with none", () => {
    expect(probeRows([probed("ssh", [{ layer: "request", check: "udp-response", value: "up", ts: iso(1) }]), probed("x", [])])).toEqual([]);
  });
});

describe("runningDrivers (#2901)", () => {
  const eps = [
    { component_id: "a", driver: "web" },
    { component_id: "a", driver: "snmp" },
    { component_id: "a", driver: "web" },
    { component_id: "a" },
    { component_id: "b", driver: "other" },
  ];
  it("lists the component's endpoint drivers once each, in order", () => {
    expect(runningDrivers(eps, "a")).toEqual(["web", "snmp"]);
  });
  it("is empty when the component has no driver endpoint", () => {
    expect(runningDrivers(eps, "z")).toEqual([]);
  });
});

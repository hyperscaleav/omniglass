import { drawerHref } from "./drawer_address";
import { api } from "../api/client";
import type { PlacementBody, EndpointWebhookBody, ReachGateReasonBody, ReachRejectionBody, ReachSessionBody, ReachTLSBody } from "../api/api.gen";
import { share, spans } from "./timeline";
import { query } from "@solidjs/router";

// The reachability data layer: a thin typed wrapper over the generated client
// plus the pure read-time derivations the panel renders. The API returns the raw
// state state, the probe-layer signals, and the recent transition history; the
// 4-state state word, the availability strip, the uptime hint, and the "why"
// reason line are all derived here from those real fields (never invented). Shapes
// follow the OpenAPI (see api/reachability.go).
//
// The strip itself is not reachability's own: transitions-to-spans lives in
// lib/timeline, shared with the health history, so both surfaces read a recorded
// transition the same way.

// stalenessWindowMs mirrors v2's ~150s: a state older than this is stale, its
// value no longer trusted as live.
export const STALENESS_WINDOW_MS = 150_000;

export type ReachState = { value: string; ts: string };
// A layer's value is the probe's state word (#1592): "up"/"down" for a ping,
// "open"/"closed" for a port, "up"/"down" for a request answered. The probe
// result lives in the property lane, stored only when it changes.
// observed_at (#3091): the last probe run that delivered the reading; ts is when it last changed.
export type ReachLayer = { layer: string; check: string; value: string; detail?: string; ts: string; observed_at?: string };
export type ReachHistory = { ts: string; value: string };
export type ReachEndpoint = {
  // The endpoint's uuid, the address its custom methods take (:retry, #1059).
  // Always on the wire; optional here so a fixture that never retries need not
  // mint one.
  id?: string;
  endpoint: string;
  // The friendly string an operator reads for this endpoint. The row's
  // identity field is called `endpoint`, not `name`, so a caller adapts it to
  // the structural `Labelled` shape before rendering it.
  label?: string;
  transport: string;
  address?: string;
  outpost?: string;
  // Where the outpost came from (the pin, a binding, the default, #3514): the
  // tip on the "via" words says it.
  placement?: PlacementBody;
  // Who probes the endpoint (#3513); absent on a push endpoint.
  collected_by?: "outpost" | "server" | "none";
  // Why reachability is null (#981), present only while it is: no outpost is assigned
  // to probe the endpoint, or its outpost has not landed a first probe.
  pending?: "no-outpost" | "awaiting-probe";
  // Why the probe reads as it does, on a transport that is not udp or snmp:
  // the probe's bare word (refused, timeout) or the sentence the server's
  // address guard gives when it will not dial the address (#3513).
  reason?: string;
  // When ingest last landed a batch this endpoint's task delivered, by the
  // server's clock, whatever the batch carried (#933). The one freshness
  // every endpoint has, a driver endpoint's included.
  last_seen?: string;
  reachability: ReachState | null;
  // The layer-7 rungs (#812): responds (the protocol itself answered) and,
  // only when a credential was tried, auth. Absent until a probe climbs them.
  // The transport rung's reading, with the reason it landed down when one was
  // stored (#2567): refused (a datagram port that answered ICMP port-unreachable)
  // or timeout (silence).
  responsive?: (ReachState & { reason?: string }) | null;
  authenticated?: ReachState | null;
  // The held session, when the endpoint has held one (#1059): its latest
  // state, when it changed, and why (lib/session reads it).
  session?: ReachSessionBody;
  // The gate a terminal refusal holds, whether or not a session is held: its
  // rung and class (ADR-0158), for a changed key the pinned and offered keys
  // (#1035), and why it holds and since when (#1110).
  rejection?: ReachRejectionBody;
  // Every other reason the gate holds (#1650, #1657): a disruptive command, an
  // unreachable probe, an upstream gateway. Absent when none holds.
  gate_reasons?: ReachGateReasonBody[];
  // A tls endpoint's handshake and certificate (#1035): lib/tls reads it.
  tls?: ReachTLSBody;
  // A webhook endpoint's block (#1024): a push endpoint, no ladder, read by
  // last_seen (last heard), its scheme and refusals.
  webhook?: EndpointWebhookBody;
  layers: ReachLayer[];
  history: ReachHistory[];
};
export type Reachability = { component: string; endpoints: ReachEndpoint[] };

export const reachabilityQuery = query(getReachability, "reachability");

export async function getReachability(name: string): Promise<Reachability> {
  const { data, error } = await api.GET("/components/{name}/reachability", { params: { path: { name } } });
  if (error) throw error;
  return data as Reachability;
}

// A state word is the read-time 4-state derivation the pill renders. responding
// = latest state up and fresh; down = down and fresh; stale = a state exists
// but is older than the staleness window; unknown = no state yet.
export type ReachWord = "responding" | "down" | "stale" | "unknown";

export function reachWord(v: ReachState | null, now: number = Date.now()): ReachWord {
  if (!v) return "unknown";
  const age = now - new Date(v.ts).getTime();
  if (age > STALENESS_WINDOW_MS) return "stale";
  return v.value === "up" ? "responding" : "down";
}

// A pending notice is the reason an endpoint has no state yet and where the
// operator acts on it: the Outposts page to make an outpost and assign it, or the
// assigned outpost's blade to see whether it is running (#981).
export type PendingNotice = { text: string; href: string; linkLabel: string };

export function pendingNotice(iface: ReachEndpoint): PendingNotice | null {
  if (iface.reachability) return null;
  switch (iface.pending) {
    case "no-outpost":
      return {
        text: "No outpost is assigned and server collection is off, so nothing probes this endpoint. Assign it to an outpost, or turn server collection on.",
        href: "/outposts",
        linkLabel: "Open Outposts",
      };
    case "awaiting-probe":
      if (iface.collected_by === "server") {
        return { text: "Waiting for the server's first probe of this endpoint.", href: "/settings", linkLabel: "Open settings" };
      }
      return {
        text: `Waiting for outpost ${iface.outpost}'s first probe of this endpoint.`,
        href: drawerHref("outpost", iface.outpost ?? ""),
        linkLabel: "Open outpost",
      };
    default:
      return null;
  }
}

// lastSeenAt is when the endpoint last delivered anything: the server's
// last_seen stamp. Nothing a sample carries will do. The state is stored
// only when it changes, so its ts is the last TRANSITION (#931); a driver's
// instanced series is not stamped with the endpoint, an unchanged property
// writes no row, and an outpost's clock can date a sample ahead (#933). Null
// before any stamp.
export function lastSeenAt(iface: ReachEndpoint): string | null {
  return iface.last_seen ?? null;
}

// endpointWord is the pill's word for one endpoint: the state's value, aged
// by last_seen. Before any stamp it ages by the state's own time, which can
// only read older than the truth, never fresher.
export function endpointWord(iface: ReachEndpoint, now: number = Date.now()): ReachWord {
  if (!iface.reachability) return "unknown";
  return reachWord({ value: iface.reachability.value, ts: lastSeenAt(iface) ?? iface.reachability.ts }, now);
}

// A segment of the availability strip: one contiguous stretch in a single state,
// with its share of the window (0..1) so the strip renders as flex weights.
export type Segment = { value: string; weight: number };

// segments builds the availability strip from the transition history over a
// window ending at now, through the shared timeline primitive. The strip only
// needs the state and its share of the window, so the span's wall-clock bounds are
// dropped here (the health history keeps them, to say how long a state lasted).
export function segments(history: ReachHistory[], state: ReachState | null, now: number = Date.now()): Segment[] {
  return spans(history, state?.value ?? null, now).map((s) => ({ value: s.value, weight: s.weight }));
}

// uptime is the fraction of the window spent up, as a whole-number percent, for
// the "N% up" hint. Derived from the same spans the strip renders.
export function uptime(history: ReachHistory[], state: ReachState | null, now: number = Date.now()): number | null {
  return share(spans(history, state?.value ?? null, now), (v) => v === "up");
}

// reason is the "why" line for a down interface: it reads the layer pattern to
// explain the failure. A host that answers ping but refuses the port is a service
// fault on a live box; a host that fails ping is unreachable outright. Returns an
// empty string when the interface is not down or the layers do not explain it.
export function reason(iface: ReachEndpoint, now: number = Date.now()): string {
  if (endpointWord(iface, now) !== "down") return "";
  // The server's address guard says why it will not dial, in a sentence. A
  // probe's own word is a single token and keeps the layer reading below.
  if (iface.reason && /\s/.test(iface.reason)) return iface.reason;
  const ping = iface.layers.find((l) => l.check === "icmp-reachable");
  const port = iface.layers.find((l) => l.check === "tcp-open");
  if (ping && layerUp(ping) && port && !layerUp(port)) {
    return "Host answers ping but the control port is refused: service down, box up.";
  }
  if (!port && iface.responsive && requestHeld(iface)) {
    // A gated request rung (#1037): the component answered with a refusal
    // retrying cannot fix, and the outpost sends nothing more under it.
    return `The component refused the endpoint's request in a way retrying cannot fix (${iface.rejection?.class ?? "refused"}): nothing is sent to it until the endpoint changes or someone retries it.`;
  }
  if (ping && layerUp(ping) && !port && iface.responsive?.value === "down" && iface.responsive.reason === "refused" && (iface.transport === "udp" || iface.transport === "snmp")) {
    // A datagram port that answered ICMP port-unreachable (#2567): the host is up
    // and nothing listens on the port, which silence cannot say.
    return "Host answers ping, but the port is closed: the host answered the request with an ICMP port-unreachable, so nothing is listening on it. The service is stopped or listens on another port.";
  }
  if (ping && layerUp(ping) && !port && iface.responsive?.value === "down" && iface.transport === "snmp") {
    // An snmp endpoint (#821): its rung is a get, and v2c drops a wrong
    // community silently, so the cause cannot be narrowed.
    return "Host answers ping, but the agent does not answer its get: the agent is stopped, the community is wrong (a v2c agent drops a wrong community silently, so the two cannot be told apart), or the datagrams are lost.";
  }
  if (ping && layerUp(ping) && !port && iface.responsive?.value === "down") {
    // A udp endpoint (#1037): no port to open, so the rung is the request.
    return "Host answers ping, but the endpoint's request goes unanswered: an open udp port cannot be detected, so a request answered is the transport rung. The service is down, the port is filtered, or the datagrams are lost.";
  }
  if (ping && !layerUp(ping)) {
    return "Host does not answer ping: unreachable on the network.";
  }
  if (port && !layerUp(port)) {
    return "The control port is refused or timing out.";
  }
  return "";
}

// requestRung is an endpoint's transport rung where it is a request answered
// (#1037): an endpoint with no port to open (udp), read off the request layer
// the read serves (or, from a read that serves none, its responsive rung).
// true answered, false not; undefined for an endpoint whose rung is a connect
// or a handshake (a port layer), or an icmp endpoint.
export function requestRung(iface: ReachEndpoint): boolean | undefined {
  if (iface.transport === "icmp") return undefined;
  if (iface.layers.some((l) => l.check === "tcp-open")) return undefined;
  const layer = requestLayer(iface);
  if (layer) return layerUp(layer);
  if (!iface.responsive) return undefined;
  return iface.responsive.value === "up";
}

// requestHeld reports a request rung a refusal holds, beneath which nothing
// is sent: a gate at the transport rung, or for snmp at the session rung too,
// since every v2c get carries the refused community (#821).
export function requestHeld(iface: ReachEndpoint): boolean {
  const rung = iface.rejection?.rung;
  return rung === "responsive" || (iface.transport === "snmp" && rung === "authenticated");
}

// requestLayer is the request rung the read serves for a udp endpoint, with
// its round trip while answered.
export function requestLayer(iface: ReachEndpoint): ReachLayer | undefined {
  return iface.layers.find((l) => l.layer === "request");
}

// layerUp reads a probe layer's state word as reached: a ping that is up, a
// port that is open, a request that is answered.
export function layerUp(l: ReachLayer): boolean {
  return l.value === "up" || l.value === "open";
}

// layerWord renders a probe layer's state as its per-layer word.
export function layerWord(l: ReachLayer): string {
  const up = layerUp(l);
  if (l.check === "tcp-open") return up ? "open" : "closed";
  return up ? "up" : "down";
}

// upstreamHolds reads which components currently hold this one, from the
// reachability read of the component itself: each endpoint's gate carries an
// upstream reason whose source is the uuid of the component holding it (the
// root of the chain). Keyed by that uuid; the value is the holder's name when
// the caller may read it. A holder the caller may not open comes with no
// source (#3040) and is kept under the key "": the component is still held,
// only by something this reader is not shown.
export function upstreamHolds(reach: Reachability | undefined): Map<string, string> {
  const out = new Map<string, string>();
  for (const ep of reach?.endpoints ?? []) {
    const reasons = (ep as { gate_reasons?: ReachGateReasonBody[] | null }).gate_reasons ?? [];
    for (const r of reasons) {
      if (r.kind === "upstream") out.set(r.source ?? "", r.source ? (r.component ?? "") : "");
    }
  }
  return out;
}

// distantHolders are the components holding this one that are not among its
// direct upstreams: a gate reason names the root of a chain (a switch behind
// a core), so with the core down the bar's own upstream, the switch, carries
// no mark and the root is named beside the list instead.
export function distantHolders(holds: Map<string, string>, upstreams: { upstream_id: string }[]): { id: string; name: string }[] {
  const direct = new Set(upstreams.map((u) => u.upstream_id));
  return [...holds].filter(([id]) => !direct.has(id)).map(([id, name]) => ({ id, name }));
}

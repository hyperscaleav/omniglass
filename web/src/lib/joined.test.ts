import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { endingWords, joinRows, joinedBy, joinedSentence, joinedWords } from "./joined";
import { CONNECTION_KINDS } from "./connections.gen";
import type { Dependencies, Dependency } from "./dependencies";
import type { Relationship } from "./relationships";
import { uuidFor } from "./testids";

const CODEC = uuidFor("codec");
const PLATFORM = uuidFor("platform");

const rel = (over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor(`r-${over.value ?? "dev-1"}-${over.type ?? "manages"}`), type: "manages", by: "hand",
    upstream_kind: "component", upstream: "platform", upstream_label: "UCC Platform", upstream_id: PLATFORM, upstream_verb: "manages",
    downstream_kind: "component", downstream: "codec", downstream_id: CODEC, downstream_verb: "managed by",
    key: "ucc-device-id", value: "dev-1", comes_through: ["values", "commands"], created_at: "2026-12-01T00:00:00Z", ...over,
  }) as Relationship;
const edge = (component: string, upstream: string, kind: Dependency["kind"], over: Partial<Dependency> = {}): Dependency =>
  ({ component, component_id: uuidFor(component), upstream, upstream_id: uuidFor(upstream), kind, created_at: "2026-12-01T00:00:00Z", ...over });
const deps = (over: Partial<Dependencies>): Dependencies => ({ component: "codec", upstreams: [], dependents: [], ...over });
// A connection: what feeds what, by which kind, from which port, carrying what.
const conn = (upstream: string, downstream: string, kind: string, port?: string, carries: string[] = [], over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor(`c-${upstream}-${downstream}-${kind}`), type: "connection", kind, by: "hand", upstream_kind: "component", upstream, upstream_id: uuidFor(upstream), upstream_verb: "", upstream_instance: "",
    downstream_kind: "component", downstream, downstream_id: uuidFor(downstream), downstream_verb: "", upstream_port: port, comes_through: [], presence: "live", created_at: "2026-12-01T00:00:00Z",
    carries: carries.map((protocol) => ({ protocol, direction: "forward", provider: "from" })), ...over,
  }) as Relationship;
const says = (rows: { other: { name: string }; verb: string; on: string }[]) => rows.map((r) => `${joinedWords(r)}: ${r.other.name}`);

describe("joinRows", () => {
  it("has a row from each read, with the record and what comes through on a managed one alone", () => {
    const rows = joinRows("component", CODEC, [rel(), conn("pdu", "codec", "power-cord", "1", ["ac_power"])], deps({ upstreams: [edge("codec", "nuc", "host")] }));
    expect(says(rows)).toEqual(["managed by: platform", "powered by, outlet 1: pdu", "hosted by: nuc"]);
    expect(rows.map((r) => [r.record, r.through])).toEqual([["dev-1", "Values and commands"], ["", ""], ["", ""]]);
    expect(rows.map((r) => [r.cable, r.carries])).toEqual([["", ""], ["Power cord", "AC power"], ["", ""]]);
    expect(rows.map((r) => [!!r.end, !!r.conn, !!r.edge])).toEqual([[true, false, false], [false, true, false], [false, false, true]]);
  });

  it("words a connection and a host from this side, both ways, with the port it comes from", () => {
    const rels = [
      conn("a", "codec", "power-cord", "3", ["ac_power"]), conn("b", "codec", "network-link", "ge3", ["network", "poe"]), conn("d", "codec", "hdmi-cable", undefined, ["audio", "video"]),
      conn("codec", "e", "power-cord", "4", ["ac_power"]), conn("codec", "f", "network-link", "ge4", ["network"]), conn("codec", "h", "speaker-wire", undefined, ["audio"]),
    ];
    const rows = joinRows("component", CODEC, rels, deps({ upstreams: [edge("codec", "c", "host")], dependents: [edge("g", "codec", "host")] }));
    expect(says(rows)).toEqual([
      "powered by, outlet 3: a", "connected to, port ge3: b", "connected to: d",
      "powers, from outlet 4: e", "connected to, on port ge4: f", "connected to: h",
      "hosted by: c", "hosts: g",
    ]);
    expect(rows.map((r) => r.relies)).toEqual([true, true, true, false, false, false, true, false]);
    expect(rows[1]!.carries).toBe("Network, PoE");
    expect(joinedSentence(rows[0]!, "pdu-1")).toBe("Powered by pdu-1, outlet 3");
    expect(joinedSentence(rows[1]!, "switch-1")).toBe("Connected to switch-1, port ge3");
  });

  it("has words for every kind in the catalog, and says a kind it does not know as it is", () => {
    for (const k of CONNECTION_KINDS) expect(joinRows("component", CODEC, [conn("a", "codec", k.name)], undefined)[0]).toMatchObject({ verb: k.downstreamVerb, cable: k.label });
    expect(joinRows("component", CODEC, [conn("a", "codec", "not-a-connection-kind", "x1", ["not-a-protocol"])], undefined)[0]).toMatchObject({ verb: "connected to", on: "port x1", cable: "not-a-connection-kind", carries: "not-a-protocol" });
  });

  // The hints are written by hand, so they are held to the lists the server goes by: what a
  // command takes down and which polls wait (the catalog), and which alarms are explained.
  it("says of an outage what the catalog and the correlation rules say", () => {
    const read = (f: string) => JSON.parse(readFileSync(resolve(process.cwd(), "../docs/src/generated", f), "utf8"));
    const { kinds, protocols } = read("connections.json") as { kinds: { name: string; reached_through: boolean; carries: { protocol: string }[] }[]; protocols: { name: string; takes_down: string }[] };
    type Entry = { sample_key: string; same_port?: boolean };
    const { rules } = read("correlation-rules.json") as { rules: { event: Entry[]; related_event: Entry[]; relationship: { protocols: string[]; side: string } }[] };
    const ways = [...kinds.map((k) => ({ name: k.name, waits: k.reached_through, carries: k.carries.map((c) => c.protocol) })), { name: "host", waits: false, carries: ["host"] }];
    for (const way of ways) {
      const joining = rules.filter((r) => r.relationship.protocols.some((p) => way.carries.includes(p)));
      // A rule reads the end the event's component leans on, or what is plugged into its port.
      const along = joining.filter((r) => r.relationship.side === "upstream");
      const plugged = joining.some((r) => r.relationship.side === "downstream");
      const restarts = protocols.some((p) => way.carries.includes(p.name) && p.takes_down === "reboot");
      for (const side of ["up", "down"] as const) {
        const hint = joinedBy(way.name, side, "ge2").hint?.("switch-1") ?? "";
        const at = `${way.name}, ${side}`;
        expect(/shown as the cause/.test(hint), `${at}: names a cause`).toBe(along.length > 0);
        expect(/signal/.test(hint), `${at}: no signal`).toBe(along.some((r) => r.event.some((e) => e.sample_key === "signal-state")));
        expect(/the port goes down/.test(hint), `${at}: a dark port`).toBe(along.some((r) => r.related_event.some((e) => e.same_port === true && e.sample_key === "link-state")));
        expect(/the outlet is switched off/.test(hint), `${at}: an outlet off`).toBe(along.some((r) => r.related_event.some((e) => e.same_port === true && e.sample_key === "outlet-state")));
        expect(/cause of the dark port/.test(hint), `${at}: what is plugged in explains the port`).toBe(side === "down" && plugged);
        expect(/checks on .* pause/.test(hint), `${at}: polls wait`).toBe(way.waits);
        expect(/restart/.test(hint), `${at}: a restart`).toBe(restarts);
      }
    }
  });

  it("says it with the names, and of a port only where there is one", () => {
    const say = (kind: string, side: "up" | "down", port?: string) => joinedBy(kind, side, port).hint!("Network Switch");
    expect(say("network-link", "up", "ge2")).toBe(
      "This component gets its network from port ge2 of Network Switch. If the port goes down or Network Switch stops answering, that is shown as the cause when this component stops answering. While Network Switch does not answer, checks on this component from the same outpost pause.",
    );
    expect(say("network-link", "down", "ge2")).toBe(
      "Network Switch gets its network from port ge2 of this component. If the port goes down or this component stops answering, that is shown as the cause when Network Switch stops answering. While this component does not answer, checks on Network Switch from the same outpost pause. If something else takes Network Switch down, such as lost power, it is shown as the cause of the dark port too.",
    );
    expect(say("network-link", "down")).toBe(
      "Network Switch gets its network from this component. If this component stops answering, that is shown as the cause when Network Switch stops answering. While this component does not answer, checks on Network Switch from the same outpost pause.",
    );
    expect(say("power-cord", "up", "3")).toBe("This component gets its power from outlet 3 of Network Switch. If the outlet is switched off or Network Switch stops answering, that is shown as the cause when this component stops answering.");
  });

  it("says what ending a connection changes, and nothing of a cause that stays", () => {
    const end = (kind: string, port: string | undefined, another = false) => endingWords(kind, port, "Switch", "Camera", another);
    expect(end("network-link", "ge2")).toBe("Camera will no longer be shown as connected to Switch, port ge2. If Switch goes down, it will no longer be given as the cause when Camera does too.");
    expect(end("network-link", "ge2", true)).toBe("Camera will no longer be shown as connected to Switch, port ge2.");
    expect(end("hdmi-cable", undefined)).toBe("Camera will no longer be shown as connected to Switch. If Switch goes down, it will no longer be given as the cause when Camera has no signal.");
    expect(end("rs232-control", undefined)).toBe("Camera will no longer be shown as connected to Switch.");
  });

  it("names what feeds this one when the reader may not open it, with no id", () => {
    const rows = joinRows("component", CODEC, [conn("pdu", "codec", "power-cord", "3", ["ac_power"], { upstream_id: undefined }), conn("sw", "codec", "network-link", undefined, [], { upstream_id: undefined })], undefined);
    expect(rows.map((r) => [r.other.id, r.other.name, r.relies])).toEqual([["", "pdu", true], ["", "sw", true]]);
    expect(new Set(rows.map((r) => r.key)).size).toBe(2);
  });

  it("reads manages and schedules from the managing component's side too", () => {
    const rows = joinRows("component", PLATFORM, [rel(), rel({ type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_kind: "system", downstream: "room", downstream_id: uuidFor("room"), value: "cal-1" })], undefined);
    expect(says(rows)).toEqual(["manages: codec", "schedules: room"]);
    expect(rows.every((r) => !r.relies)).toBe(true);
    // A system is only ever the one managed or scheduled.
    expect(says(joinRows("system", uuidFor("room"), [rel({ downstream_kind: "system", downstream: "room", downstream_id: uuidFor("room") })], undefined))).toEqual(["managed by: platform"]);
  });

  it("has a row for each way one thing is joined, and one row for one way known by two records", () => {
    const rows = joinRows("component", CODEC, [rel(), rel({ value: "zr-9", key: "ucc-room-id" }), conn("platform", "codec", "network-link")], deps({ upstreams: [edge("codec", "platform", "host")] }));
    expect(says(rows)).toEqual(["managed by: platform", "connected to: platform", "hosted by: platform"]);
    expect(rows[0]!.record).toBe("dev-1, zr-9");
    expect(new Set(rows.map((r) => r.key)).size).toBe(3);
  });

  it("keeps the rows of the read that answered when the other did not", () => {
    expect(says(joinRows("component", CODEC, undefined, deps({ upstreams: [edge("codec", "nuc", "host")] })))).toEqual(["hosted by: nuc"]);
    expect(says(joinRows("component", CODEC, [rel()], undefined))).toEqual(["managed by: platform"]);
    expect(joinRows("component", CODEC, undefined, undefined)).toEqual([]);
  });
});

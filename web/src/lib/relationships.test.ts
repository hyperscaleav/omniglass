import { describe, expect, it } from "vitest";
import { carried, dataEnd, endCarriesData, endDetails, endKey, endRecords, endSentence, groupByEnd, instanceTip, joinVerbs, managedCounts, matches, relationshipsHref, upstreamOf, wherePaths, panelRow, panelRows, sentence, worstFreshness, type PanelRow, type Relationship } from "./relationships";
import { uuidFor } from "./testids";

const PLATFORM = uuidFor("ucc-platform");
const CODEC = uuidFor("codec");

const rel = (over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor("r1"),
    type: "manages",
    by: "hand",
    upstream_kind: "component",
    upstream: "ucc-platform",
    upstream_id: PLATFORM,
    upstream_instance: "dev-42",
    upstream_verb: "manages",
    downstream_kind: "component",
    downstream: "codec",
    downstream_id: CODEC,
    downstream_verb: "managed by",
    key: "ucc-device-id",
    value: "dev-42",
    created_at: "2026-12-01T00:00:00Z",
    ...over,
  }) as Relationship;

describe("managedCounts", () => {
  it("counts each thing it manages or schedules once, however many records it is known by, and nothing it is itself managed by", () => {
    const rels = [
      rel(),
      rel({ id: uuidFor("r2"), value: "zr-9" }),
      rel({ id: uuidFor("r3"), downstream_kind: "system", downstream: "room-1", downstream_id: uuidFor("room-1") }),
      rel({ id: uuidFor("r4"), type: "schedules", downstream_kind: "system", downstream: "room-1", downstream_id: uuidFor("room-1") }),
      rel({ id: uuidFor("r5"), upstream_id: uuidFor("other"), downstream_id: PLATFORM }),
      rel({ id: uuidFor("r6"), type: "membership", downstream_kind: "system", downstream_id: uuidFor("room-2") }),
    ];
    expect(managedCounts(rels, PLATFORM)).toEqual({ systems: 1, components: 1 });
    expect(managedCounts(undefined, PLATFORM)).toEqual({ systems: 0, components: 0 });
  });
});

describe("relationshipsHref", () => {
  it("opens a component on its Relationships tab, and a system on its page", () => {
    expect(relationshipsHref("component", CODEC)).toBe(`/components/${CODEC}?tab=relationships`);
    expect(relationshipsHref("system", CODEC)).toBe(`/systems/${CODEC}`);
  });
});

describe("panelRow", () => {
  it("reads from the downstream's side: the verb is managed by, the other end is the managing component", () => {
    const row = panelRow(rel(), "component", CODEC);
    expect(row.side).toBe("downstream");
    expect(row.other.name).toBe("ucc-platform");
    expect(sentence(row)).toBe("Managed by ucc-platform");
  });

  it("reads from the upstream's side: the verb is manages, the other end is what is managed", () => {
    const row = panelRow(rel(), "component", PLATFORM);
    expect(row.side).toBe("upstream");
    expect(sentence(row)).toBe("Manages codec");
  });

  it("names the other end by its label when it has one", () => {
    expect(sentence(panelRow(rel({ upstream_label: "UCC Platform" }), "component", CODEC))).toBe("Managed by UCC Platform");
  });

  it("reads a schedules row in its own words", () => {
    const s = rel({ type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_kind: "system", downstream: "boardroom" });
    expect(sentence(panelRow(s, "system", "boardroom"))).toBe("Scheduled by ucc-platform");
  });

  it("is always the downstream on a system, whatever id the page was opened by", () => {
    const row = panelRow(rel({ downstream_kind: "system", downstream: "boardroom" }), "system", "boardroom");
    expect(row.side).toBe("downstream");
  });
});

describe("panelRows", () => {
  it("lists what manages this page first, then what it manages, by record", () => {
    const other = rel({ id: uuidFor("o"), upstream: "alpha-service", upstream_id: uuidFor("alpha"), downstream: "ucc-platform", downstream_id: PLATFORM, value: "p-1", upstream_instance: "p-1" });
    const room = rel({ id: uuidFor("s"), type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_kind: "system", downstream: "codec", downstream_id: uuidFor("room"), value: "dev-42" });
    const onPlatform = panelRows([rel({ id: uuidFor("z"), value: "dev-9", upstream_instance: "dev-9" }), room, other, rel()], "component", PLATFORM);
    // what manages the platform first, then its own records by value, manages before schedules
    expect(onPlatform.map((r) => `${r.side}:${r.instance}:${r.rel.type}`)).toEqual([
      "downstream:p-1:manages",
      "upstream:dev-9:manages",
      "upstream:dev-42:manages",
      "upstream:dev-42:schedules",
    ]);
  });

  it("sorts numbers as numbers", () => {
    const rows = panelRows([rel({ id: uuidFor("a"), value: "dev-10" }), rel({ id: uuidFor("b"), value: "dev-9" })], "component", PLATFORM);
    expect(rows.map((r) => r.instance)).toEqual(["dev-9", "dev-10"]);
  });

  it("is empty for no list", () => {
    expect(panelRows(undefined, "component", CODEC)).toEqual([]);
  });
});

describe("matches", () => {
  const row = panelRow(rel({ downstream_label: "Boardroom Codec" }), "component", PLATFORM);
  it("looks in the other end's name and label and in the record, ignoring case", () => {
    expect(matches(row, "")).toBe(true);
    expect(matches(row, "BOARDROOM")).toBe(true);
    expect(matches(row, "codec")).toBe(true);
    expect(matches(row, "dev-4")).toBe(true);
    expect(matches(row, "nope")).toBe(false);
  });
});

// A line names the other end and never the ID a managing component knows it by, so two
// lines that would read the same need something more (#3633). It is worked out
// for each thing, never for each relationship, and it is never an ID (#3739).
describe("lines that would read the same", () => {
  const on = (id: string, downstream: string, value: string) =>
    panelRow(rel({ id, downstream, downstream_id: downstream, downstream_label: "Huddle 1", value, upstream_instance: value }), "component", "platform");
  const details = (...rows: PanelRow[]) => {
    const ends = groupByEnd(rows);
    const m = endDetails(ends, () => undefined);
    return ends.map((e) => m.get(e.key));
  };

  it("says nothing more on a line that is the only one of its kind", () => {
    expect(details(on("1", "hq-huddle-1", "a"))).toEqual([undefined]);
  });

  it("adds the name where two things share a label", () => {
    expect(details(on("1", "hq-huddle-1", "a"), on("2", "regional-huddle-1", "b"))).toEqual(["hq-huddle-1", "regional-huddle-1"]);
  });

  it("puts no ID on the line of a thing known by two IDs, and needs nothing of it", () => {
    expect(details(on("1", "hq-huddle-1", "a"), on("2", "hq-huddle-1", "b"))).toEqual([undefined]);
  });

  it("names the thing, never an ID, when a thing known by two IDs shares its label with another", () => {
    expect(details(on("1", "hq-huddle-1", "a"), on("2", "hq-huddle-1", "b"), on("3", "regional-huddle-1", "c"))).toEqual(["hq-huddle-1", "regional-huddle-1"]);
  });

  it("leaves the address to tell two apart where it can", () => {
    const ends = groupByEnd([on("1", "hq-huddle-1", "a"), on("2", "regional-huddle-1", "b")]);
    expect(endDetails(ends, (r) => `Floor ${r.other.name}`).size).toBe(0);
  });
});

// A later phase adds power, connection, host and signal relationships, which join
// two things and carry no data. Rows of those types must not show an undefined
// record, or open a panel framed as what a managing component reports.
describe("a type that carries no data", () => {
  const joined = (type: string, over: Partial<Relationship> = {}) =>
    rel({ id: uuidFor(`x-${type}`), type, key: undefined, value: undefined, upstream_instance: undefined, upstream_verb: "powers", downstream_verb: "powered by", comes_through: [], ...over } as Partial<Relationship>);

  it.each(["power", "connection", "host", "signal"])("says no record and opens nothing for a %s row", (type) => {
    const row = panelRow(joined(type), "component", CODEC);
    expect(row.instance).toBe("");
    expect(sentence(row)).toBe("Powered by ucc-platform");
    expect(instanceTip(row)).toBeUndefined();
    const end = groupByEnd([row])[0];
    expect(endCarriesData(end)).toBe(false);
    expect(dataEnd(end)).toBeUndefined();
    expect(endRecords(end)).toEqual([]);
    expect(carried(end.rows.map((r) => r.rel))).toBe("");
    expect(endSentence(end)).toBe("Powered by ucc-platform");
  });

  it("frames a thing joined both ways as what the managing component reports: only the relationships that carry data", () => {
    const end = groupByEnd([panelRow(rel(), "component", CODEC), panelRow(joined("power"), "component", CODEC)])[0];
    expect(endCarriesData(end)).toBe(true);
    expect(dataEnd(end)!.rows.map((r) => r.rel.type)).toEqual(["manages"]);
  });

  it("tells the record of a row that carries data", () => {
    expect(instanceTip(panelRow(rel({ upstream_label: "UCC Platform" }), "component", CODEC))).toEqual({ label: "ID in UCC Platform:", id: "dev-42" });
  });
});

// What comes through a row, from what the server says each relationship passes
// on (#3739): the card's "Comes through" column.
describe("carried", () => {
  it("says values and commands for a manages row, values for a schedules row, once each", () => {
    expect(carried([rel({ comes_through: ["values", "commands"] })])).toBe("Values and commands");
    expect(carried([rel({ type: "schedules", comes_through: ["values"] })])).toBe("Values");
    expect(carried([rel({ comes_through: ["values"] }), rel({ comes_through: ["commands", "values"] })])).toBe("Values and commands");
  });

  it("is empty when nothing comes through, or the server did not say", () => {
    expect(carried([rel({ comes_through: [] })])).toBe("");
    expect(carried([rel({ comes_through: null })])).toBe("");
  });
});

// The card's "Record" column: each ID a managing component knows the thing by.
describe("endRecords", () => {
  it("lists each record of a thing once, in order", () => {
    const rows = [rel(), rel({ id: uuidFor("r2"), key: "ucc-room-id", value: "zr-9" }), rel({ id: uuidFor("r3") })].map((r) => panelRow(r, "component", PLATFORM));
    expect(endRecords(groupByEnd(rows)[0])).toEqual(["dev-42", "zr-9"]);
  });
});

// The component a value, event or log line came through, named by the
// relationship it came through (#3739).
describe("upstreamOf", () => {
  it("says managed by for managed_by and scheduled by for scheduled_by", () => {
    expect(upstreamOf({ managed_by: { name: "ucc-platform" } })).toEqual({ verb: "managed by", by: { name: "ucc-platform" } });
    expect(upstreamOf({ scheduled_by: { name: "booking-calendar", label: "Booking Calendar" } })).toEqual({ verb: "scheduled by", by: { name: "booking-calendar", label: "Booking Calendar" } });
  });

  it("is nothing for what its owner reported itself", () => {
    expect(upstreamOf({})).toBeUndefined();
    expect(upstreamOf(null)).toBeUndefined();
    expect(upstreamOf({ managed_by: null, scheduled_by: null })).toBeUndefined();
  });
});

describe("joinVerbs", () => {
  it("joins the catalog's words: one verb stays, a shared 'by' is said once", () => {
    expect(joinVerbs(["manages"])).toBe("manages");
    expect(joinVerbs(["manages", "schedules"])).toBe("manages and schedules");
    expect(joinVerbs(["managed by", "scheduled by"])).toBe("managed and scheduled by");
    expect(joinVerbs(["managed by", "scheduled by", "powered by"])).toBe("managed, scheduled and powered by");
    expect(joinVerbs(["manages", "manages"])).toBe("manages");
  });

  it("joins whole verbs that share no ending, never inventing one", () => {
    expect(joinVerbs(["connects to", "manages"])).toBe("connects to and manages");
  });
});

describe("groupByEnd", () => {
  const byRoom = rel({ id: uuidFor("m"), key: "ucc-room-id", value: "zr-9", upstream_instance: "zr-9" });
  const rows = (kind: "component" | "system", id: string, rels: Relationship[]) => rels.map((r) => panelRow(r, kind, id));

  it("makes one row of a thing known by two records, with both relationships and one sentence", () => {
    const ends = groupByEnd(rows("component", CODEC, [rel({ upstream_label: "UCC Platform" }), { ...byRoom, upstream_label: "UCC Platform" } as Relationship]));
    expect(ends).toHaveLength(1);
    expect(ends[0].rows).toHaveLength(2);
    expect(endSentence(ends[0])).toBe("Managed by UCC Platform");
    expect(ends[0].key).toBe(endKey(ends[0].rows[0]));
  });

  it("reads the same from the managing component's side", () => {
    const ends = groupByEnd(rows("component", PLATFORM, [rel({ downstream_label: "Codec" }), { ...byRoom, downstream_label: "Codec" } as Relationship]));
    expect(ends).toHaveLength(1);
    expect(endSentence(ends[0])).toBe("Manages Codec");
  });

  it("keeps two things apart, and the two sides of one thing apart, in the order given", () => {
    const other = rel({ id: uuidFor("o"), downstream: "codec-2", downstream_id: uuidFor("codec-2"), value: "dev-43", upstream_instance: "dev-43" });
    const ends = groupByEnd(rows("component", PLATFORM, [rel(), other]));
    expect(ends.map((e) => e.other.name)).toEqual(["codec", "codec-2"]);
    expect(groupByEnd([...rows("component", PLATFORM, [rel()]), ...rows("component", CODEC, [rel()])])).toHaveLength(2);
  });
});

describe("worstFreshness", () => {
  it("is the worst of the row's relationships, and fresh when all are", () => {
    expect(worstFreshness(["fresh", "fresh"])).toBe("fresh");
    expect(worstFreshness(["fresh", "never"])).toBe("never");
    expect(worstFreshness(["never", "late"])).toBe("late");
    expect(worstFreshness(["late", "missing", "fresh"])).toBe("missing");
    expect(worstFreshness([])).toBe("fresh");
  });
});

describe("wherePaths", () => {
  // A thing's path is its steps root first, so it reads like the page's breadcrumb.
  const thing = (key: string, label: string, path: string[], name = key) => ({ key, label, name, path });

  it("says the whole path, root first, joined with a slash", () => {
    const out = wherePaths([thing("a", "Codec", ["Headquarters", "Tower", "Floor 12", "Auditorium"]), thing("b", "Display", ["Annex"])]);
    expect(out.get("a")).toBe("Headquarters / Tower / Floor 12 / Auditorium");
    expect(out.get("b")).toBe("Annex");
  });

  it("gives two things with one label in different places different paths, and adds nothing", () => {
    const out = wherePaths([thing("a", "Bar", ["Hq", "Huddle 1"]), thing("b", "Bar", ["Regional 01", "Huddle 1"])]);
    expect(out.get("a")).toBe("Hq / Huddle 1");
    expect(out.get("b")).toBe("Regional 01 / Huddle 1");
  });

  it("is blank for a thing in no place, and adds the name only to things with one label and one path", () => {
    const out = wherePaths([
      thing("a", "Bar", [], "bar-a"),
      thing("b", "Bar", [], "bar-b"),
      thing("c", "Lone", [], "lone"),
      thing("d", "Cam", ["Hq"], "cam-d"),
      thing("e", "Cam", ["Hq"], "cam-e"),
    ]);
    expect(out.get("a")).toBe("bar-a");
    expect(out.get("b")).toBe("bar-b");
    expect(out.get("c")).toBe("");
    expect(out.get("d")).toBe("Hq (cam-d)");
    expect(out.get("e")).toBe("Hq (cam-e)");
  });
});

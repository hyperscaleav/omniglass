import { describe, expect, it } from "vitest";
import { dataEnd, endCarriesData, endDetails, endKey, endSentence, groupByEnd, instanceTip, joinVerbs, matches, wherePaths, panelRow, panelRows, sentence, worstFreshness, type PanelRow, type Relationship } from "./relationships";
import { uuidFor } from "./testids";

const PLATFORM = uuidFor("ucc-platform");
const CODEC = uuidFor("codec");

const rel = (over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor("r1"),
    type: "observation",
    by: "hand",
    upstream_kind: "component",
    upstream: "ucc-platform",
    upstream_id: PLATFORM,
    upstream_instance: "dev-42",
    upstream_verb: "observes",
    downstream_kind: "component",
    downstream: "codec",
    downstream_id: CODEC,
    downstream_verb: "observed by",
    key: "ucc-device-id",
    value: "dev-42",
    created_at: "2026-12-01T00:00:00Z",
    ...over,
  }) as Relationship;

describe("panelRow", () => {
  it("reads from the downstream's side: the verb is observed by, the other end is the service", () => {
    const row = panelRow(rel(), "component", CODEC);
    expect(row.side).toBe("downstream");
    expect(row.other.name).toBe("ucc-platform");
    expect(sentence(row)).toBe("Observed by ucc-platform");
  });

  it("reads from the upstream's side: the verb is observes, the other end is what is observed", () => {
    const row = panelRow(rel(), "component", PLATFORM);
    expect(row.side).toBe("upstream");
    expect(sentence(row)).toBe("Observes codec");
  });

  it("names the other end by its label when it has one", () => {
    expect(sentence(panelRow(rel({ upstream_label: "UCC Platform" }), "component", CODEC))).toBe("Observed by UCC Platform");
  });

  it("uses port for a management relationship on a port, which has no key", () => {
    const m = rel({ type: "management", key: undefined, value: undefined, upstream_instance: "3", upstream_verb: "manages", downstream_verb: "managed by" });
    expect(sentence(panelRow(m, "component", CODEC))).toBe("Managed by ucc-platform on port 3");
  });

  it("is always the downstream on a system, whatever id the page was opened by", () => {
    const row = panelRow(rel({ downstream_kind: "system", downstream: "boardroom" }), "system", "boardroom");
    expect(row.side).toBe("downstream");
  });
});

describe("panelRows", () => {
  it("lists what observes this page first, then what it observes, and keeps a record's two facts together", () => {
    const manage = rel({ id: uuidFor("m"), type: "management", upstream_verb: "manages", downstream_verb: "managed by" });
    const other = rel({ id: uuidFor("o"), upstream: "alpha-service", upstream_id: uuidFor("alpha"), downstream: "ucc-platform", downstream_id: PLATFORM, value: "p-1", upstream_instance: "p-1" });
    const rows = panelRows([manage, rel()], "component", CODEC);
    expect(rows.map((r) => r.rel.id)).toEqual([rel().id, manage.id]);
    const onPlatform = panelRows([rel({ id: uuidFor("z"), value: "dev-9", upstream_instance: "dev-9" }), manage, other, rel()], "component", PLATFORM);
    // what observes the platform first, then its own records by value, observed before managed
    expect(onPlatform.map((r) => `${r.side}:${r.instance}:${r.rel.type}`)).toEqual([
      "downstream:p-1:observation",
      "upstream:dev-9:observation",
      "upstream:dev-42:observation",
      "upstream:dev-42:management",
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

// A line names the other end and never the ID a service knows it by, so two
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
// two things and carry no data. Rows of those types must not read as "on port N",
// show an undefined ID, or open a panel framed as what a service reports.
describe("a type that carries no data", () => {
  const joined = (type: string, over: Partial<Relationship> = {}) =>
    rel({ id: uuidFor(`x-${type}`), type, key: undefined, value: undefined, upstream_instance: undefined, upstream_verb: "powers", downstream_verb: "powered by", ...over } as Partial<Relationship>);

  it.each(["power", "connection", "host", "signal"])("says no port, no ID and opens nothing for a %s row", (type) => {
    const row = panelRow(joined(type), "component", CODEC);
    expect(row.port).toBeUndefined();
    expect(row.instance).toBe("");
    expect(sentence(row)).toBe("Powered by ucc-platform");
    expect(instanceTip(row)).toBeUndefined();
    const end = groupByEnd([row])[0];
    expect(endCarriesData(end)).toBe(false);
    expect(dataEnd(end)).toBeUndefined();
    expect(endSentence(end)).toBe("Powered by ucc-platform");
  });

  it("does not call a keyless row of such a type a port, even with an instance set", () => {
    expect(panelRow(joined("connection", { upstream_instance: "3" }), "component", CODEC).port).toBeUndefined();
  });

  it("frames a thing joined both ways as what the service reports: only the relationships that carry data", () => {
    const end = groupByEnd([panelRow(rel(), "component", CODEC), panelRow(joined("power"), "component", CODEC)])[0];
    expect(endCarriesData(end)).toBe(true);
    expect(dataEnd(end)!.rows.map((r) => r.rel.type)).toEqual(["observation"]);
  });

  it("tells the ID of a row that carries data, and never prints undefined", () => {
    expect(instanceTip(panelRow(rel({ upstream_label: "UCC Platform" }), "component", CODEC))).toEqual({ label: "ID in UCC Platform:", id: "dev-42" });
    const m = panelRow(rel({ type: "management", key: undefined, value: undefined, upstream_instance: undefined } as Partial<Relationship>), "component", CODEC);
    expect(instanceTip(m)).toBeUndefined();
  });
});

describe("joinVerbs", () => {
  it("joins the catalog's words: one verb stays, a shared 'by' is said once", () => {
    expect(joinVerbs(["observes"])).toBe("observes");
    expect(joinVerbs(["observes", "manages"])).toBe("observes and manages");
    expect(joinVerbs(["observed by", "managed by"])).toBe("observed and managed by");
    expect(joinVerbs(["observed by", "managed by", "powered by"])).toBe("observed, managed and powered by");
    expect(joinVerbs(["observes", "observes"])).toBe("observes");
  });

  it("joins whole verbs that share no ending, never inventing one", () => {
    expect(joinVerbs(["connects to", "manages"])).toBe("connects to and manages");
  });
});

describe("groupByEnd", () => {
  const manage = rel({ id: uuidFor("m"), type: "management", upstream_verb: "manages", downstream_verb: "managed by" });
  const rows = (kind: "component" | "system", id: string, rels: Relationship[]) => rels.map((r) => panelRow(r, kind, id));

  it("makes one row of a thing observed and managed, with both relationships and one sentence", () => {
    const ends = groupByEnd(rows("component", CODEC, [rel({ upstream_label: "UCC Platform" }), { ...manage, upstream_label: "UCC Platform" } as Relationship]));
    expect(ends).toHaveLength(1);
    expect(ends[0].rows).toHaveLength(2);
    expect(endSentence(ends[0])).toBe("Observed and managed by UCC Platform");
    expect(ends[0].key).toBe(endKey(ends[0].rows[0]));
  });

  it("reads the same from the service's side", () => {
    const ends = groupByEnd(rows("component", PLATFORM, [rel({ downstream_label: "Codec" }), { ...manage, downstream_label: "Codec" } as Relationship]));
    expect(ends).toHaveLength(1);
    expect(endSentence(ends[0])).toBe("Observes and manages Codec");
  });

  it("keeps two things apart, and the two sides of one thing apart, in the order given", () => {
    const other = rel({ id: uuidFor("o"), downstream: "codec-2", downstream_id: uuidFor("codec-2"), value: "dev-43", upstream_instance: "dev-43" });
    const ends = groupByEnd(rows("component", PLATFORM, [rel(), other]));
    expect(ends.map((e) => e.other.name)).toEqual(["codec", "codec-2"]);
    expect(groupByEnd([...rows("component", PLATFORM, [rel()]), ...rows("component", CODEC, [rel()])])).toHaveLength(2);
  });

  it("says each port, once, on the line", () => {
    const on = (port: string, id: string) => rel({ id: uuidFor(id), type: "management", key: undefined, value: undefined, upstream_instance: port, upstream_verb: "manages", downstream_verb: "managed by" });
    expect(endSentence(groupByEnd(rows("component", CODEC, [on("3", "p3")]))[0])).toBe("Managed by ucc-platform on port 3");
    expect(endSentence(groupByEnd(rows("component", CODEC, [on("3", "p3"), on("4", "p4")]))[0])).toBe("Managed by ucc-platform on ports 3, 4");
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

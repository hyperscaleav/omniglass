import { describe, expect, it } from "vitest";
import { catalogOf, formTypes, instanceInput, matches, panelRow, rowDetails, panelRows, relies, rowMark, sentence, singular, wantsCarries, type Relationship } from "./relationships";
import { CATALOG } from "./relationships.testkit";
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

  it("says port for a management relationship on a port, which has no key, from the catalog", () => {
    const m = rel({ type: "management", key: undefined, value: undefined, upstream_instance: "3", upstream_verb: "manages", downstream_verb: "managed by" });
    expect(sentence(panelRow(m, "component", CODEC, CATALOG))).toBe("Managed by ucc-platform on port 3");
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
// lines that would read the same need something more (#3633).
describe("lines that would read the same", () => {
  const on = (id: string, downstream: string, value: string) =>
    panelRow(rel({ id, downstream, downstream_id: downstream, downstream_label: "Huddle 1", value, upstream_instance: value }), "component", "platform");
  const details = (...rows: ReturnType<typeof on>[]) => {
    const m = rowDetails(rows, () => undefined);
    return rows.map((r) => m.get(r.rel.id));
  };

  it("says nothing more on a line that is the only one of its kind", () => {
    expect(details(on("1", "hq-huddle-1", "a"))).toEqual([undefined]);
  });

  it("adds the name where two things share a label", () => {
    expect(details(on("1", "hq-huddle-1", "a"), on("2", "regional-huddle-1", "b"))).toEqual(["hq-huddle-1", "regional-huddle-1"]);
  });

  it("adds the ID where one thing is linked twice", () => {
    expect(details(on("1", "hq-huddle-1", "a"), on("2", "hq-huddle-1", "b"))).toEqual(["a", "b"]);
  });

  it("leaves the address to tell two apart where it can", () => {
    const rows = [on("1", "hq-huddle-1", "a"), on("2", "regional-huddle-1", "b")];
    expect(rowDetails(rows, (r) => `Floor ${r.other.name}`).size).toBe(0);
  });
});

// The words for a row come from the driver (upstream_row) or, failing that,
// from the catalog: never from a table of the console's own (#3634).
describe("the row a relationship is on", () => {
  const power = (over: Partial<Relationship> = {}) =>
    rel({ id: uuidFor("p"), type: "power", key: undefined, value: undefined, upstream: "pdu-1", upstream_id: uuidFor("pdu"), upstream_instance: "3", upstream_verb: "powers", downstream_verb: "powered by", ...over });

  it("names the row with the driver's word", () => {
    expect(sentence(panelRow(power({ upstream_row: "outlet" }), "component", CODEC, CATALOG))).toBe("Powered by pdu-1 on outlet 3");
    expect(sentence(panelRow(power({ upstream_row: "outlet" }), "component", uuidFor("pdu"), CATALOG))).toBe("Powers codec on outlet 3");
  });

  it("falls back to the catalog's word when the type names one kind of row", () => {
    const c = rel({ type: "connection", key: undefined, upstream_instance: "ge2", downstream_verb: "connected through" });
    expect(sentence(panelRow(c, "component", CODEC, CATALOG))).toBe("Connected through ucc-platform on port ge2");
  });

  it("says only the row where the catalog has several kinds and the driver says none", () => {
    expect(sentence(panelRow(power(), "component", CODEC, CATALOG))).toBe("Powered by pdu-1 on 3");
  });

  it("says nothing of a row for a relationship on none", () => {
    expect(sentence(panelRow(power({ upstream_instance: undefined }), "component", CODEC, CATALOG))).toBe("Powered by pdu-1");
  });

  it("names the row of the downstream too", () => {
    const r = power({ upstream_row: "outlet", downstream_instance: "2", downstream_row: "supply" });
    expect(sentence(panelRow(r, "component", CODEC, CATALOG))).toBe("Powered by pdu-1 on outlet 3, supply 2");
  });
});

describe("singular", () => {
  it("reads a catalog noun as one row", () => {
    expect(singular("outlets")).toBe("outlet");
    expect(singular("supplies")).toBe("supply");
    expect(singular("card-slots")).toBe("card slot");
  });
});

describe("relies", () => {
  it("is true for a type whose upstream's state explains its downstream", () => {
    expect(["power", "connection", "host", "signal"].map((n) => relies(CATALOG.get(n)))).toEqual([true, true, true, true]);
    expect(relies(CATALOG.get("observation"))).toBe(false);
    expect(relies(CATALOG.get("management"))).toBe(false);
    expect(relies(undefined)).toBe(false);
  });
});

describe("rowMark", () => {
  const on = (over: Partial<Relationship>) =>
    panelRow(rel({ type: "connection", key: undefined, upstream: "switch-1", upstream_instance: "ge2", upstream_row: "port", downstream_verb: "connected through", ...over }), "component", CODEC, CATALOG);

  it("says a row its upstream reports off, in the upstream's own word", () => {
    expect(rowMark(on({ upstream_state: "down", upstream_off: true }))?.text).toBe("port ge2 down");
    expect(rowMark(on({ type: "power", upstream_row: "outlet", upstream_instance: "3", upstream_state: "off", upstream_off: true }))?.text).toBe("outlet 3 off");
  });
  it("says nothing of a row that is on", () => {
    expect(rowMark(on({ upstream_state: "up", upstream_off: false }))).toBeUndefined();
    expect(rowMark(on({}))).toBeUndefined();
  });
});

describe("panelRows of the types that rely on their upstream", () => {
  const pdu = uuidFor("pdu");
  const out = (n: string, down: string) =>
    rel({ id: uuidFor(`o${n}`), type: "power", key: undefined, value: undefined, upstream: "pdu-1", upstream_id: pdu, upstream_instance: n, downstream: down, downstream_id: uuidFor(down), upstream_verb: "powers", downstream_verb: "powered by" });

  it("lists a PDU's outlets in outlet order, whatever the names of what they feed", () => {
    const rows = panelRows([out("10", "alpha"), out("2", "zulu"), out("1", "mike")], "component", pdu, CATALOG);
    expect(rows.map((r) => r.instance)).toEqual(["1", "2", "10"]);
  });

  it("lists what a component relies on first, the infrastructure before the services", () => {
    const sw = rel({ id: uuidFor("c"), type: "connection", key: undefined, upstream: "switch-1", upstream_id: uuidFor("sw"), upstream_instance: "ge1", downstream_verb: "connected through" });
    const rows = panelRows([rel(), out("4", "codec"), sw], "component", CODEC, CATALOG);
    expect(rows.map((r) => r.rel.type)).toEqual(["connection", "power", "observation"]);
  });
});

describe("the form's types", () => {
  it("offers the types made between two components with no record: what relies on what", () => {
    expect(formTypes(CATALOG).map((t) => t.name)).toEqual(["connection", "host", "power", "signal"]);
  });
  it("labels the input by the type's rows, and says when it must be named", () => {
    expect(instanceInput(CATALOG.get("power")!)).toEqual({ label: "Outlet, port or output", required: true });
    expect(instanceInput(CATALOG.get("connection")!)).toEqual({ label: "Port", required: false });
    expect(instanceInput(CATALOG.get("host")!)).toEqual({ label: "Card slot", required: false });
  });
  it("asks what a type carries only where it has the column", () => {
    expect([...CATALOG.values()].filter(wantsCarries).map((t) => t.name)).toEqual(["signal"]);
  });
  it("is made of a list", () => {
    expect(catalogOf([...CATALOG.values()]).get("power")?.upstream_verb).toBe("powers");
    expect(catalogOf(undefined).size).toBe(0);
  });
});

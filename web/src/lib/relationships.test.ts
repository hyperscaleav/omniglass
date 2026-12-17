import { describe, expect, it } from "vitest";
import { matches, panelRow, panelRows, sentence, type Relationship } from "./relationships";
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
    expect(sentence(row)).toBe("Observed by ucc-platform on record dev-42");
  });

  it("reads from the upstream's side: the verb is observes, the other end is what is observed", () => {
    const row = panelRow(rel(), "component", PLATFORM);
    expect(row.side).toBe("upstream");
    expect(sentence(row)).toBe("Observes codec on record dev-42");
  });

  it("names the other end by its label when it has one", () => {
    expect(sentence(panelRow(rel({ upstream_label: "UCC Platform" }), "component", CODEC))).toBe("Observed by UCC Platform on record dev-42");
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

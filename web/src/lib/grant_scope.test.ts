import { describe, it, expect } from "vitest";
import { scopeNodes, type ScopeRows } from "./grant_scope";
import { flattenTree } from "./treeselect";
import { uuidFor } from "./testids";

// The rows a grant can be made on (#4443). parent is a name and parent_id an
// id, as the API sends them.
const row = (key: string, extra: Record<string, unknown> = {}, parent?: string) => ({
  id: uuidFor(key),
  name: key,
  label: key,
  ...(parent ? { parent, parent_id: uuidFor(parent) } : {}),
  ...extra,
});

const rows = (over: Partial<Record<keyof ScopeRows, unknown[]>> = {}) =>
  ({ locations: [], types: [], systems: [], components: [], ...over }) as ScopeRows;

const shape = (nodes: ReturnType<typeof scopeNodes>) => flattenTree(nodes).map((o) => `${"  ".repeat(o.depth)}${o.label}`);

describe("scopeNodes", () => {
  it.each(["location", "system", "component"] as const)("nests a %s under its parent by id", (kind) => {
    const list = [row("inner", {}, "outer"), row("outer")];
    expect(shape(scopeNodes(kind, rows({ [`${kind}s`]: list })))).toEqual(["outer", "  inner"]);
  });

  it.each(["location", "system", "component"] as const)("keeps a %s whose parent is not listed, at the top", (kind) => {
    const list = [row("inner", {}, "hidden"), row("other")];
    expect(shape(scopeNodes(kind, rows({ [`${kind}s`]: list })))).toEqual(["inner", "other"]);
  });

  it("orders locations by their type, as the location picker does", () => {
    const types = [
      { id: uuidFor("site"), name: "site", allowed_parent_types: [] },
      { id: uuidFor("annex"), name: "annex", allowed_parent_types: ["site"] },
    ];
    const locations = [row("alpha", { location_type: "annex" }), row("zulu", { location_type: "site" })];
    expect(shape(scopeNodes("location", rows({ locations, types })))).toEqual(["zulu", "alpha"]);
  });

  it("shows the name where there is no label", () => {
    const [node] = scopeNodes("system", rows({ systems: [row("hall-1", { label: "" })] }));
    expect([node.label, node.full]).toEqual(["hall-1", "hall-1"]);
  });

  const one = (nodes: ReturnType<typeof scopeNodes>, key: string) => {
    const n = nodes.find((x) => x.id === uuidFor(key))!;
    return { tell: n.tell, full: n.full };
  };

  it("adds nothing to a label that only one thing has", () => {
    const nodes = scopeNodes("location", rows({ locations: [row("east"), row("lab", {}, "east")] }));
    expect(one(nodes, "lab")).toEqual({ tell: "", full: "lab" });
  });

  it("tells same labels under different parents apart by the parents", () => {
    const locations = [row("east"), row("west"), row("e-lab", { label: "Lab" }, "east"), row("w-lab", { label: "Lab" }, "west")];
    const nodes = scopeNodes("location", rows({ locations }));
    expect(one(nodes, "e-lab")).toEqual({ tell: "east", full: "east / Lab" });
    expect(one(nodes, "w-lab")).toEqual({ tell: "west", full: "west / Lab" });
  });

  it("tells same labels with no parent apart by where they are placed", () => {
    const locations = [row("east"), row("west")];
    const components = [
      row("a", { label: "Display", location_id: uuidFor("east") }),
      // A location this reader may not open is still named on the row.
      row("b", { label: "Display", location_label: "Vault" }),
    ];
    const nodes = scopeNodes("component", rows({ locations, components }));
    expect(one(nodes, "a")).toEqual({ tell: "east", full: "east / Display" });
    expect(one(nodes, "b")).toEqual({ tell: "Vault", full: "Vault / Display" });
  });

  it("names the parent a reader cannot open, to tell two apart", () => {
    const systems = [
      row("a", { label: "Half", parent: "hall", parent_label: "Main hall" }),
      row("b", { label: "Half", parent: "annex" }),
    ];
    const nodes = scopeNodes("system", rows({ systems }));
    expect([one(nodes, "a").tell, one(nodes, "b").tell]).toEqual(["Main hall", "annex"]);
  });

  // The server sends no parent at all for a location under one the reader
  // cannot open, so only the address is left to tell two apart.
  it("tells two locations under parents a reader cannot open apart by address", () => {
    const lab = (key: string, path: string) => row(key, { name: "lab", label: "Lab", path });
    const nodes = scopeNodes("location", rows({ locations: [lab("a", "east.lab"), lab("b", "west.lab")] }));
    expect(one(nodes, "a")).toEqual({ tell: "east.lab", full: "Lab (east.lab)" });
    expect(one(nodes, "b")).toEqual({ tell: "west.lab", full: "Lab (west.lab)" });
  });

  it("uses the parent and the place together when neither is enough alone", () => {
    const locations = [row("east"), row("west")];
    const bar = (key: string, at: string) => row(key, { label: "Bar", location_id: uuidFor(at) });
    const mic = (key: string, bar: string, at: string) => row(key, { label: "Mic", location_id: uuidFor(at) }, bar);
    const components = [bar("b1", "east"), row("b2", { label: "Rack", location_id: uuidFor("west") }), mic("m1", "b1", "east"), mic("m2", "b2", "east"), mic("m3", "b1", "west")];
    const nodes = scopeNodes("component", rows({ locations, components }));
    expect(one(nodes, "m1").tell).toBe("Bar, at east");
  });

  it("falls back to the name when two are alike in every other way", () => {
    const locations = [row("east")];
    const components = [row("display-1", { label: "Display", location_id: uuidFor("east") }), row("display-2", { label: "Display", location_id: uuidFor("east") })];
    const nodes = scopeNodes("component", rows({ locations, components }));
    expect(one(nodes, "display-1")).toEqual({ tell: "display-1", full: "Display (display-1)" });
  });
});

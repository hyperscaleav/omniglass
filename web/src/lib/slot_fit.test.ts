import { describe, expect, it } from "vitest";
import cases from "./slot_fit.fixture.json";
import { uuidFor } from "./testids";
import { componentMisfit, serviceUnlinked, systemMisfit, type FitCatalog } from "./slot_fit";

// The table is shared with internal/storage/slot_fit_test.go, which asks the
// server's own guard the same questions.
const catalog: FitCatalog = {
  types: cases.types.map((t) => ({ id: t.name, name: t.name, label: t.name, parent_id: t.parent })),
  products: cases.products.map((p) => ({ id: p.name, name: p.name, label: p.name, component_type_id: p.type })),
};
const slotOf = (s: { types?: string[]; products?: string[]; standards?: string[] }) => ({
  accepted_types: s.types ?? [], accepted_type_ids: s.types ?? [],
  pinned_products: s.products ?? [], pinned_product_ids: s.products ?? [],
  accepted_standards: s.standards ?? [], accepted_standard_ids: s.standards ?? [],
});

describe("componentMisfit", () => {
  for (const s of cases.slots) {
    it(`agrees with the server on the ${s.name} slot`, () => {
      const fits = cases.products.filter((p) => componentMisfit(slotOf(s), { product_id: p.name }, catalog) === null).map((p) => p.name);
      expect(fits).toEqual(s.fits);
    });
  }

  const why = (slot: string, product: string) => componentMisfit(slotOf(cases.slots.find((s) => s.name === slot)!), { product_id: product }, catalog);

  it("says what the slot takes", () => {
    expect(why("projectors-or-speakers", "fit-panel")).toBe("slot takes only fit-projector or fit-speaker");
    expect(why("one-product", "fit-panel")).toBe("slot takes only fit-beam");
    // The server judges the type first, then the pinned products.
    expect(why("type-and-product", "fit-horn")).toBe("slot takes only fit-screen");
    expect(why("type-and-product", "fit-panel")).toBe("slot takes only fit-beam or fit-horn");
  });

  it("goes by id, since an operator's type may share a shipped one's name", () => {
    const twins: FitCatalog = {
      types: [{ id: uuidFor("shipped"), name: "display", label: "Display" }, { id: uuidFor("mine"), name: "display", label: "Our display" }],
      products: [{ id: uuidFor("p"), name: "p", label: "P", component_type_id: uuidFor("mine") }],
    };
    const slot = { ...slotOf({}), accepted_types: ["display"], accepted_type_ids: [uuidFor("shipped")] };
    expect(componentMisfit(slot, { product_id: uuidFor("p") }, twins)).toBe("slot takes only Display");
  });

  it("leaves the judging to the server until it has the catalogs", () => {
    const screens = slotOf({ types: ["fit-screen"] });
    expect(componentMisfit(screens, { product_id: "fit-horn" }, {})).toBeNull();
    expect(componentMisfit(screens, { product_id: "unlisted" }, catalog)).toBeNull();
    expect(componentMisfit(screens, {}, catalog)).toBeNull();
  });
});

describe("systemMisfit", () => {
  const standards = cases.standards.map((n) => ({ id: n, name: n, label: n }));
  for (const s of cases.childSlots) {
    it(`agrees with the server on the ${s.name} slot`, () => {
      const fits = cases.children.filter((c) => systemMisfit(slotOf(s), { standard_id: c.standard }, standards) === null).map((c) => c.name);
      expect(fits).toEqual(s.fits);
    });
  }

  it("says which standards the slot takes", () => {
    expect(systemMisfit(slotOf({ standards: ["fit-half"] }), {}, standards)).toBe("slot takes only fit-half");
  });
});

// A service fills a slot only through its link to the system (#3756), which the
// server checks last. The table is shared with the server's own test.
describe("serviceUnlinked", () => {
  const withServices: FitCatalog = {
    ...catalog,
    products: [...catalog.products!, ...cases.services.map((s) => ({ id: `p-${s.name}`, name: `p-${s.name}`, label: s.name, component_type_id: "fit-screen", kind: "service" as const }))],
  };
  const linked = new Set(cases.services.filter((s) => s.linked).map((s) => s.name));
  for (const s of cases.services) {
    it(`agrees with the server on the ${s.name} service`, () => {
      const why = serviceUnlinked({ id: s.name, product_id: `p-${s.name}` }, withServices, linked);
      expect(why === null).toBe(s.fits);
    });
  }

  it("says there is no link to this system", () => {
    expect(serviceUnlinked({ id: "x", product_id: "p-fit-unlinked" }, withServices, new Set())).toBe("no link to this system");
  });

  it("holds only a service to it", () => {
    expect(serviceUnlinked({ id: "x", product_id: "fit-horn" }, withServices, new Set())).toBeNull();
  });

  it("greys nothing until the links are known, or the product is", () => {
    expect(serviceUnlinked({ id: "x", product_id: "p-fit-unlinked" }, withServices, undefined)).toBeNull();
    expect(serviceUnlinked({ id: "x", product_id: "p-fit-unlinked" }, {}, new Set())).toBeNull();
    expect(serviceUnlinked({ id: "x" }, withServices, new Set())).toBeNull();
  });
});

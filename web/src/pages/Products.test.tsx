import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { revalidate } from "@solidjs/router";
import Products from "./Products";
import { type Product } from "../lib/products";
import { type ComponentType } from "../lib/component_types";
import { type Vendor } from "../lib/vendors";
import { type Driver } from "../lib/drivers";
import { type ClassifierProperty } from "../lib/classifier_properties";
import { type PropertyRow } from "../lib/properties";
import { type Me } from "../lib/auth";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { openTree, pickTree } from "../components/TreeSelect.testkit";
import { reply, serve, type Server, type Table, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// Products is the product catalog on the flat FlatList surface (the model a
// component is an instance of). An official row is read-only, same
// invariant as the Types catalog's official rows: no edit pencil, no Delete.
// A fake API server answers the reads, the vendor and driver catalogs the
// pickers read included.
// Wire truth (api/products.go): vendor/driver/parent arrive as BOTH the kebab
// handle (vendor) and the uuid (vendor_id).
const seed: Product[] = [
  { id: uuidFor("prod-crestron-tsw-1070"), name: "crestron-tsw-1070", label: "Crestron TSW-1070", kind: "device", component_type: "touch-panel", component_type_id: uuidFor("ct-touch-panel"), vendor: "crestron", vendor_id: uuidFor("ven-crestron"), driver: "crestron-ct", driver_id: uuidFor("drv-crestron-ct"), namespace: "builtin", official: true },
  { id: uuidFor("prod-acme-panel"), name: "acme-panel", label: "Acme Panel", kind: "device", component_type: "display", component_type_id: uuidFor("ct-display"), vendor: "acme-av", vendor_id: uuidFor("ven-acme-av"), namespace: "local", official: false },
];

// The seeded component_type tree this page's Type picker renders (a slice of
// internal/seed/component_types.yaml): display is a root with its own icon,
// interactive-display a child that inherits it, touch-panel a sibling root.
// resolved_icon is the server's answer per row (#695), which is what a product
// with no override of its own now falls back to.
const componentTypes: ComponentType[] = [
  { id: uuidFor("ct-display"), name: "display", label: "Display", namespace: "builtin", official: true, forked: false, stem: "display", abbrev: "fp", icon: "monitor", resolved_icon: "monitor", default_tags: [] },
  { id: uuidFor("ct-interactive-display"), name: "interactive-display", label: "Interactive Display", namespace: "builtin", official: true, forked: false, parent: "display", parent_id: uuidFor("ct-display"), resolved_icon: "monitor", default_tags: [] },
  { id: uuidFor("ct-touch-panel"), name: "touch-panel", label: "Touch Panel", namespace: "builtin", official: true, forked: false, stem: "panel", abbrev: "tp", icon: "touchpad", resolved_icon: "touchpad", default_tags: [] },
];

const vendors: Vendor[] = [
  { id: uuidFor("ven-crestron"), name: "crestron", label: "Crestron", kind: "manufacturer", namespace: "builtin", official: true },
  { id: uuidFor("ven-acme-av"), name: "acme-av", label: "Acme AV", kind: "integrator", namespace: "local", official: false },
];
const drivers: Driver[] = [{ id: uuidFor("drv-crestron-ct"), name: "crestron-ct", label: "Crestron CT", namespace: "builtin", official: true }];

// The custom product's declared-property contract and the catalog its editor
// joins each line to; the metric lane mounts beside it, kept inert with empty
// seeds.
const contract: ClassifierProperty[] = [{ property_type_name: "serial-number", property_type_id: "serial-number-id", required: true }];
const propertyCatalog: PropertyRow[] = [
  { name: "serial-number", data_type: "string", label: "Serial number", namespace: "builtin", official: true },
  { name: "port-count", data_type: "int", label: "Port count", namespace: "builtin", official: true },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

// lateCatalogs starts the vendor, driver, and component_type catalogs EMPTY,
// so a test can deliver them after the blade is open and reproduce the order the
// pickers actually hit: the product is in hand before its three catalogs are.
let current: Server;
async function mount(me: Me = admin, lateCatalogs = false, rows: Product[] = seed, routes: Table = {}) {
  const server = (current = serve({
    "/auth/me": me,
    "/products": { products: rows },
    "/component-types": { component_types: lateCatalogs ? [] : componentTypes },
    "/vendors": { vendors: lateCatalogs ? [] : vendors },
    "/drivers": { drivers: lateCatalogs ? [] : drivers },
    "/property-types": { properties: propertyCatalog },
    "/metric-types": { metric_types: [] },
    "/products/{namespace}/{id}/properties": (req: Req) => ({ properties: req.params.id === "acme-panel" ? contract : [] }),
    "/products/{namespace}/{id}/metrics": { metrics: [] },
    // The rules panels beside the contract: the product's effective rules and the catalogs they bind from.
    "/views/products/{namespace}/{id}/event-rules": { actions: [], event_rules: [] },
    "/views/products/{namespace}/{id}/calc-rules": { actions: [], calc_rules: [] },
    "/event-rules": { event_rules: [] },
    "/event-types": { event_types: [] },
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/calc-rules": { calc_rules: [] },
    "/components": { components: [] },
    ...routes,
  }));
  const r = render(() => (
    <SignedIn><Products /></SignedIn>
  ));
  await server.settle();
  return Object.assign(r, { server });
}

// The blade of the row just clicked, once its own reads have landed.
const bladeOf = async () => {
  const el = await waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return el;
};

describe("Products page", () => {
  it("lists a seeded product, an official row shows the read-only note, and create opens for an admin", async () => {
    await mount();
    expect(await screen.findByText("Crestron TSW-1070")).toBeInTheDocument();

    // official row: the pair renders greyed with the official reason
    fireEvent.click(screen.getByText("Crestron TSW-1070"));
    const blade = await bladeOf();
    expect(within(blade).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();

    // create is available to an admin. The label match is anchored because the
    // Name field's hint mentions the label too.
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    expect(screen.getByLabelText(/^Name/)).toBeInTheDocument();
  });

  it("a custom (non-official) row carries edit and delete", async () => {
    await mount();
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });

  it("editing a custom row exposes the vendor and driver pickers", async () => {
    await mount();
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    // vendor + driver selects both offer the seeded catalog rows
    expect(within(blade).getByRole("option", { name: "Crestron" })).toBeInTheDocument();
    expect(within(blade).getByRole("option", { name: "Crestron CT" })).toBeInTheDocument();
  });

  // #260: the "None" the vendor and driver pickers offer has to reach the
  // server as the three-state string's clear (""), the same sentinel the type
  // catalogs' blades send (#716). The blade used to omit an emptied picker
  // (`|| undefined`), which the patch read as "unchanged", so choosing None and
  // saving reverted on the refetch.
  it("sends the clear when an operator picks None for the vendor and the driver", async () => {
    let sent: unknown;
    await mount(admin, false, seed, {
      "PATCH /products/{namespace}/{id}": (req: Req) => {
        sent = req.body;
        return { ...seed[1], vendor: undefined, vendor_id: undefined };
      },
    });
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    const vendor = within(blade).getByLabelText("Vendor") as HTMLSelectElement;
    expect(vendor.value).toBe(uuidFor("ven-acme-av"));
    fireEvent.change(vendor, { target: { value: "" } });
    fireEvent.click(within(blade).getByText("Save"));
    await waitFor(() => expect(sent).toBeTruthy());
    // Both pickers read None now (Acme Panel never had a driver), and both ride
    // as the clear rather than being left out of the body.
    expect(sent).toMatchObject({ vendor_id: "", driver_id: "" });
  });

  it("sends a chosen vendor by its uuid, the one row it names", async () => {
    let sent: unknown;
    await mount(admin, false, seed, {
      "PATCH /products/{namespace}/{id}": (req: Req) => {
        sent = req.body;
        return seed[1];
      },
    });
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    fireEvent.change(within(blade).getByLabelText("Vendor"), { target: { value: uuidFor("ven-crestron") } });
    fireEvent.click(within(blade).getByText("Save"));
    await waitFor(() => expect(sent).toBeTruthy());
    expect(sent).toMatchObject({ vendor_id: uuidFor("ven-crestron") });
    // The type the operator did not touch does not ride, so a shadowing local
    // type of its name cannot take it over on this save (#1434).
    expect(sent).not.toHaveProperty("component_type");
  });

  it("shows the product's own vendor when the catalogs answer after edit opened", async () => {
    // Three pickers on this blade read three separate catalogs, none of which
    // is guaranteed to answer before the operator is looking at the field. A
    // <select> holds no value it has no option for, so the vendor read "None" on
    // a product that has one, and saving in that window would have posted the
    // fallback (#772). The catalogs land by hand below, never on a timer.
    const { server } = await mount(admin, true);
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    const vendor = () => within(blade).getByLabelText("Vendor") as HTMLSelectElement;
    expect(vendor().options.length).toBe(1); // "None" alone

    server.set("/vendors", { vendors });
    server.set("/drivers", { drivers });
    server.set("/component-types", { component_types: componentTypes });
    revalidate();
    await server.settle();

    await waitFor(() => expect(vendor().options.length).toBeGreaterThan(1));
    expect(vendor().value).toBe(uuidFor("ven-acme-av"));
  });

  // The blade model (#621): a blade opens read-only, and EVERY mutating control,
  // the contract panels' declare picker and per-line edit/withdraw included,
  // appears only after the pencil flips the blade into edit mode.
  it("keeps the contract's declare/edit/withdraw controls out of read mode until the pencil flips edit", async () => {
    await mount();
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    // Read mode: the declared line renders as a fact row...
    expect(within(blade).getByText("serial-number")).toBeInTheDocument();
    expect(within(blade).getByText("required")).toBeInTheDocument();
    // ...and nothing shaped like a mutating control renders, even for an admin.
    expect(within(blade).queryByLabelText("Property to declare")).not.toBeInTheDocument();
    expect(within(blade).queryByLabelText("Metric to declare")).not.toBeInTheDocument();
    expect(within(blade).queryByLabelText("Edit serial-number")).not.toBeInTheDocument();
    expect(within(blade).queryByLabelText("Withdraw serial-number")).not.toBeInTheDocument();
    // The pencil enters edit mode; the existing controls return as they were.
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    expect(within(blade).getByLabelText("Property to declare")).toBeInTheDocument();
    expect(within(blade).getByLabelText("Edit serial-number")).toBeInTheDocument();
    expect(within(blade).getByLabelText("Withdraw serial-number")).toBeInTheDocument();
  });

  // The permissionless arm of the same rule: a viewer has no pencil, so there is
  // no route into the controls.
  it("gives a viewer no pencil and no contract controls on a custom row", async () => {
    await mount(viewer);
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    expect(within(blade).getByText("serial-number")).toBeInTheDocument();
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
    expect(within(blade).queryByLabelText("Property to declare")).not.toBeInTheDocument();
    expect(within(blade).queryByLabelText("Withdraw serial-number")).not.toBeInTheDocument();
  });

  // The product's right held at one location reaches no shared list (#4229).
  it("offers an admin of one location no New, Edit, Delete or contract control", async () => {
    await mount({ ...admin, permissions: ["*:read", "product:*", "component:*"], fleet_permissions: ["*:read"] });
    expect(screen.queryByText("New product")).toBeNull();
    fireEvent.click(screen.getByText("Acme Panel"));
    const blade = await bladeOf();
    expect(within(blade).getByText("serial-number")).toBeInTheDocument();
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
    expect(within(blade).queryByLabelText("Property to declare")).not.toBeInTheDocument();
  });

  it("hides New product for a caller without product:create", async () => {
    await mount(viewer);
    expect(screen.queryByText(/New product/i)).toBeNull();
  });
});

// #614: the component_type catalog returns as the product's type (ADR-0085),
// so classifying a product is now a required, pickable fact, not an implicit
// derivation from kind. The picker offers the seeded tree, indented by depth,
// so a nested type (interactive-display under display) reads as nested.
describe("Products type picker (#614)", () => {
  it("renders the seeded component_type tree, a child option after its parent", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    const options = await openTree(await screen.findByLabelText("Type"));
    expect(options.map((o) => o.textContent)).toEqual(["Display", "Interactive Display", "Touch Panel"]);
    // The child is indented by inline padding (drawn, not typed, so the closed
    // value reads as the bare label); the parent and the sibling root sit at the
    // first level.
    const pad = options.map((o) => parseFloat(o.style.paddingLeft));
    expect(pad[1]).toBeGreaterThan(pad[0]);
    expect(pad[2]).toBe(pad[0]);
  });

  it("blocks Create product until a type is chosen, even with a label and a kind", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    const display = screen.getByPlaceholderText("Kestrel VRoom") as HTMLInputElement;
    fireEvent.input(display, { target: { value: "Acme Screen" } });
    const submit = screen.getByRole("button", { name: /create product/i }) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    await pickTree(await screen.findByLabelText("Type"), "Display");
    expect(submit.disabled).toBe(false);
  });

  it("sends the chosen component_type on create", async () => {
    let sent: unknown;
    await mount(admin, false, [], {
      "POST /products": (req: Req) => {
        sent = req.body;
        return reply({ ...seed[1], name: "acme-screen", component_type: "display" }, 201);
      },
    });
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    fireEvent.input(screen.getByPlaceholderText("Kestrel VRoom"), { target: { value: "Acme Screen" } });
    await pickTree(await screen.findByLabelText("Type"), "Display");
    fireEvent.click(screen.getByRole("button", { name: /create product/i }));
    await waitFor(() => expect(sent).toBeTruthy());
    expect((sent as { component_type: string }).component_type).toBe("display");
  });
});

// #614: kind narrows to device/app/service; vm folds into app.
describe("Products kind options (#614/ADR-0086)", () => {
  it("offers device, app, and service, and never vm", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    const kindSelect = screen.getByLabelText("Kind") as HTMLSelectElement;
    const values = Array.from(kindSelect.options).map((o) => o.value);
    expect(values).toEqual(["device", "app", "service"]);
  });
});

// #614: the icon lives on the type, a product may override it (ADR-0085's
// "product.icon becomes an override" clause). The preview resolves the type's
// icon until the operator sets one, then resolves the override instead.
describe("Products icon fallback and override (#614)", () => {
  it("previews the classified type's icon on the create form until an override is typed", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    await pickTree(await screen.findByLabelText("Type"), "Display");
    // No override yet: the icon input carries the type's icon as its
    // placeholder, not a value (nothing has been typed).
    const iconInput = screen.getByLabelText("Icon") as HTMLInputElement;
    expect(iconInput.value).toBe("");
    expect(iconInput.placeholder).toBe("monitor");
    // Typing an override changes the placeholder's role: the value now wins.
    fireEvent.input(iconInput, { target: { value: "tv" } });
    expect(iconInput.value).toBe("tv");
  });

  it("shows a custom row's own icon in the blade, not the type's, once one is set", async () => {
    const withOverride: Product = { ...seed[1], icon: "tv" };
    await mount(admin, false, [seed[0], withOverride]);
    fireEvent.click(await screen.findByText("Acme Panel"));
    const blade = await bladeOf();
    // Read mode: the icon key text is the override, not the type's monitor.
    expect(within(blade).getByText("tv")).toBeInTheDocument();
    expect(within(blade).queryByText("monitor")).not.toBeInTheDocument();
  });
});

// The catalog addresses rows by the name (ADR-0062): the first column
// shows it, and the substring filter matches it. With uuid-shaped fixture ids
// these fail when the page feeds the uuid anywhere an operator reads or types.
describe("Products addressing honesty (#469)", () => {
  it("shows the handle in the Name column and finds the row by it in the filter", async () => {
    await mount();
    expect(await screen.findByText("Acme Panel")).toBeInTheDocument();
    const cell = screen.getByText("Acme Panel").closest("td")!;
    expect(within(cell).getByText("acme-panel")).toBeInTheDocument();
    const input = screen.getByRole("combobox") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "acme-panel" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("Acme Panel")).toBeInTheDocument();
    expect(screen.queryByText("Crestron TSW-1070")).toBeNull();
  });
});

// The reference cells join on what the wire carries: vendor/driver cells show
// the name, never the uuid.
describe("Products reference honesty (#470)", () => {
  it("renders the vendor and driver handles in the catalog cells, never uuids", async () => {
    await mount();
    expect(await screen.findByText("Crestron TSW-1070")).toBeInTheDocument();
    const row = screen.getByText("Crestron TSW-1070").closest("tr")!;
    expect(within(row).getByText("crestron")).toBeInTheDocument();
    expect(within(row).getByText("crestron-ct")).toBeInTheDocument();
    // No uuid leaks into the row.
    expect(within(row).queryByText(/00000000-0000-4000/)).toBeNull();
  });
});

// The catalog wears the shared identity cell (components/IdentityCell): one
// "Name" header whose cell carries the label over the handle, so a product reads
// the same here as it does on every other list. The separate "Name"
// column went with it: the cell already renders both.
describe("Products identity column", () => {
  it("carries both identities under one Name header", async () => {
    await mount();
    expect(await screen.findByText("Acme Panel")).toBeInTheDocument();
    const heads = screen.getAllByRole("columnheader").map((h) => h.textContent);
    expect(heads).toContain("Name");
    expect(heads.filter((h) => h === "Name")).toHaveLength(1);
    // Every other column survives, in order.
    expect(heads).toEqual(["Name", "Vendor", "Driver", "Kind", "Origin", ""]);

    const cell = screen.getByText("Acme Panel").closest("td")!;
    expect(within(cell).getByText("acme-panel")).toBeInTheDocument();
  });
});

// The create form leads with the label and derives the handle from it, so
// an operator types "Acme Panel Pro" and never has to invent `acme-panel-pro` or
// think about the character class the API enforces. This proves the page is
// WIRED to the primitive; lib/entities.test.ts proves the suppression rule
// itself, which cannot be witnessed here (once a test types into an input its
// value property no longer tracks the signal).
describe("Products create identity", () => {
  const fields = async () => {
    await mount();
    expect(await screen.findByText("Acme Panel")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /new product/i }));
    await current.settle();
    const display = screen.getByPlaceholderText("Kestrel VRoom") as HTMLInputElement;
    const key = screen.getByPlaceholderText("kestrel-vroom") as HTMLInputElement;
    return { display, key };
  };

  it("derives the handle as the label is typed", async () => {
    const { display, key } = await fields();
    fireEvent.input(display, { target: { value: "Acme Panel Pro" } });
    await waitFor(() => expect(key.value).toBe("acme-panel-pro"));
  });

  it("stops advertising the handle as derived once it is edited by hand", async () => {
    const { display, key } = await fields();
    fireEvent.input(display, { target: { value: "Acme Panel Pro" } });
    await waitFor(() => expect(key.value).toBe("acme-panel-pro"));

    fireEvent.input(key, { target: { value: "acme-panel-2" } });
    fireEvent.input(display, { target: { value: "Acme Panel Pro Mk2" } });

    await waitFor(() => expect(display.value).toBe("Acme Panel Pro Mk2"));
    expect(screen.getByText(/The address the API and CLI use/)).toBeTruthy();
    expect(screen.queryByText(/Derived from the label/)).toBeNull();
  });
});

import { describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "../testing/render";
import { tipOf } from "../testing/tip";
import ComponentIdentity from "./ComponentIdentity";
import type { IdentityValueBody, ValueOriginBody } from "../api/api.gen";
import type { Product } from "../lib/products";
import type { Vendor } from "../lib/vendors";
import { uuidFor } from "../lib/testids";

// What a component is, in the first lines of its card (#4039): the vendor and
// the product, then the values its driver says identify it.

const product = { id: uuidFor("ci-p"), name: "relay-c1", label: "Kestrel Relay C1", vendor: "kestrel", vendor_id: uuidFor("ci-v") } as Product;
const vendor = { id: uuidFor("ci-v"), name: "kestrel", label: "Kestrel", support_phone: "+1 303 555 0104" } as Vendor;
const own: ValueOriginBody = { kind: "polled", label: "relay, poll system", summary: "Read by relay's system poll over https." };
const typed: ValueOriginBody = { kind: "declared", label: "declared", summary: "" };
const via = (id?: string): ValueOriginBody => ({ kind: "polled", label: "ucc-rooms", summary: "Read by ucc-rooms' devices poll. Managed by UCC Platform.", managed_by: { name: "hq-meeting-1", label: "UCC Platform", id } });
const serial: IdentityValueBody = { key: "serial-number", label: "Serial number", lane: "property", value: "SN-1183", value_origin: own };
const mac = (id?: string): IdentityValueBody => ({ key: "mac-address", label: "MAC address", lane: "property", value: "02:82:0b:a1:64:7e", value_origin: via(id) });

const pairs = () => [...screen.getByTestId("component-identity").querySelectorAll("dt")].map((dt) => `${dt.textContent}: ${dt.nextElementSibling!.textContent}`);

describe("ComponentIdentity", () => {
  it("reads the vendor, the product, then the values in the order they came, each alone", () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} vendor={vendor} values={[serial, mac(uuidFor("ci-ucc"))]} />);
    expect(pairs()).toEqual(["Vendor: Kestrel", "Product: Kestrel Relay C1", "Serial number: SN-1183", "MAC address: 02:82:0b:a1:64:7e"]);
    expect(screen.getByRole("link", { name: "Kestrel" }).getAttribute("href")).toContain("/vendors?open=kestrel");
    expect(screen.getByRole("link", { name: "Kestrel Relay C1" }).getAttribute("href")).toContain("/products?open=relay-c1");
    // The support phone is on the vendor's own page.
    expect(document.body.textContent).not.toContain("555");
  });

  it("names what the reader may not open as plain text", () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} values={[mac()]} />);
    expect(pairs()).toEqual(["Vendor: kestrel", "Product: Kestrel Relay C1", "MAC address: 02:82:0b:a1:64:7e"]);
    cleanup();
    render(() => <ComponentIdentity productName="relay-c1" values={[]} />);
    expect(pairs()).toEqual(["Product: relay-c1"]);
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("says where a value came from in its hint, on focus", async () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} values={[mac(uuidFor("ci-ucc"))]} />);
    expect(await tipOf(within(screen.getByTestId("identity-mac-address")).getByTestId("identity-value"))).toBe("Read by ucc-rooms' devices poll. Managed by UCC Platform.");
  });

  it("opens the hint on a tap, where there is no hover", async () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} values={[serial]} />);
    const value = screen.getByTestId("identity-value");
    for (const type of ["pointerdown", "pointerup", "click"]) fireEvent(value, Object.assign(new MouseEvent(type, { bubbles: true }), { pointerType: "touch" }));
    expect((await screen.findByRole("tooltip")).textContent).toBe("Read by relay's system poll over https.");
  });

  it("marks a typed value that is not the reported one, and its hint has both", async () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} values={[{ ...serial, value_origin: typed, reported: "SN-5D36", reported_origin: own }]} />);
    const pair = screen.getByTestId("identity-serial-number");
    // No words beside the value: the colour, and a mark for a reader who does not see it.
    expect(pair.textContent).toBe("Serial numberSN-1183");
    const value = within(pair).getByTestId("identity-value");
    expect(value.className).toContain("text-warning");
    expect(within(value).getByRole("img", { name: "Differs from the reported SN-5D36" })).toBeTruthy();
    expect(await tipOf(value)).toBe("TypedSN-1183ReportedSN-5D36Read by relay's system poll over https.");
  });

  it("reads a metric with its unit", () => {
    render(() => <ComponentIdentity values={[{ key: "rated-power", label: "Rated power", lane: "metric", value: 400, unit: "W", value_origin: own }]} />);
    expect(pairs()).toEqual(["Rated power: 400 W"]);
  });

  // A driver may list as many as it wants (#4039).
  it("holds a long list in aligned columns, every value whole", () => {
    const long = "rack-07.building-12.campus-north.av.example.internal";
    const values = Array.from({ length: 8 }, (_, i): IdentityValueBody => ({ key: `id-${i}`, label: `Identifier ${i}`, lane: "property", value: i % 3 === 0 ? `${long}-${i}` : `V${i}`, value_origin: own }));
    render(() => <ComponentIdentity productName="relay-c1" product={product} vendor={vendor} values={values} />);
    expect(pairs().slice(2)).toEqual(values.map((v) => `${v.label}: ${v.value}`));
    // One grid lays out every line, so columns line up; nothing truncates.
    expect(screen.getByTestId("component-identity").className).toContain("auto-fit");
    for (const v of screen.getAllByTestId("identity-value")) {
      expect(v.className).toContain("wrap-anywhere");
      expect(v.className).not.toContain("truncate");
    }
    // A long one has two columns to wrap in.
    expect(screen.getByTestId("identity-id-0").className).toContain("col-span-2");
    expect(screen.getByTestId("identity-id-1").className).not.toContain("col-span-2");
  });

  it("takes no space with nothing to say", () => {
    render(() => <ComponentIdentity values={[]} />);
    expect(screen.queryByTestId("component-identity")).toBeNull();
  });
});

import { describe, expect, it } from "vitest";
import { render, screen, within } from "../testing/render";
import ComponentIdentity from "./ComponentIdentity";
import type { IdentityValueBody, ValueOriginBody } from "../api/api.gen";
import type { Product } from "../lib/products";
import type { Vendor } from "../lib/vendors";
import { uuidFor } from "../lib/testids";

// What a component is, in the first lines of its card (#4039): the product and
// its vendor, then the values its driver says identify it.

const product = { id: uuidFor("ci-p"), name: "relay-c1", label: "Kestrel Relay C1", vendor: "kestrel", vendor_id: uuidFor("ci-v") } as Product;
const vendor = { id: uuidFor("ci-v"), name: "kestrel", label: "Kestrel", support_phone: "+1 303 555 0104" } as Vendor;
const own: ValueOriginBody = { kind: "polled", label: "relay, poll system", summary: "" };
const typed: ValueOriginBody = { kind: "declared", label: "declared", summary: "" };
const via = (id?: string): ValueOriginBody => ({ kind: "polled", label: "ucc-rooms", summary: "", managed_by: { name: "hq-meeting-1", label: "UCC Platform", id } });
const serial: IdentityValueBody = { key: "serial-number", label: "Serial number", lane: "property", value: "SN-1183", value_origin: own };
const mac = (id?: string): IdentityValueBody => ({ key: "mac-address", label: "MAC address", lane: "property", value: "02:82:0b:a1:64:7e", value_origin: via(id) });

const pairs = () => [...screen.getByTestId("component-identity").querySelectorAll("dt")].map((dt) => `${dt.textContent}: ${dt.nextElementSibling!.textContent}`);

describe("ComponentIdentity", () => {
  it("reads the product, the vendor with its phone, then the values in the order they came", () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} vendor={vendor} values={[serial, mac(uuidFor("ci-ucc"))]} />);
    expect(pairs()).toEqual(["Product: Kestrel Relay C1", "Vendor: Kestrel+1 303 555 0104", "Serial number: SN-1183", "MAC address: 02:82:0b:a1:64:7e through UCC Platform"]);
    expect(screen.getByRole("link", { name: "Kestrel Relay C1" }).getAttribute("href")).toContain("/products?open=relay-c1");
    expect(screen.getByRole("link", { name: "+1 303 555 0104" }).getAttribute("href")).toBe("tel:+13035550104");
    expect(screen.getByRole("link", { name: "UCC Platform" }).getAttribute("href")).toContain(`/components/${uuidFor("ci-ucc")}`);
  });

  it("names what the reader may not open as plain text", () => {
    render(() => <ComponentIdentity productName="relay-c1" values={[mac()]} />);
    expect(pairs()).toEqual(["Product: relay-c1", "MAC address: 02:82:0b:a1:64:7e through UCC Platform"]);
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("shows a typed value and, marked, the different one that is reported", () => {
    render(() => <ComponentIdentity productName="relay-c1" product={product} values={[{ ...serial, value_origin: typed, reported: "SN-5D36", reported_origin: via() }]} />);
    const pair = screen.getByTestId("identity-serial-number");
    expect(pair.textContent).toBe("Serial numberSN-1183reported SN-5D36 through UCC Platform");
    expect(within(pair).getByTestId("identity-reported").className).toContain("text-warning");
  });

  it("reads a value a calc rule made with its rule, and a metric with its unit", () => {
    render(() => (
      <ComponentIdentity
        values={[
          { key: "asset-tag", lane: "property", value: "A-7", value_origin: { kind: "calculated", label: "", summary: "", rule: "tag-of", rule_id: uuidFor("ci-r") } },
          { key: "rated-power", label: "Rated power", lane: "metric", value: 400, unit: "W", value_origin: own },
        ]}
      />
    ));
    expect(pairs()).toEqual(["asset-tag: A-7 by calc rule tag-of", "Rated power: 400 W"]);
  });

  it("takes no space with nothing to say", () => {
    render(() => <ComponentIdentity values={[]} />);
    expect(screen.queryByTestId("component-identity")).toBeNull();
  });
});

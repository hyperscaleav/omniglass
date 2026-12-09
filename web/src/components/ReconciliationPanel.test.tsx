import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ReconciliationPanel from "./ReconciliationPanel";
import type { ValueOriginBody } from "../api/api.gen";
import { type EffectiveProperty, type PropertyOwnerKind } from "../lib/owner_properties";
import { serve } from "../testing/server";

// The panel reads the owner's properties read (#1297), the same cache entry the
// Properties panel fills, so the two never disagree. The rows come from a fake server. Drift is the server's flag, rendered as-is.
const row = (p: Partial<EffectiveProperty> & { property_type_name: string }): EffectiveProperty => ({
  property_type_id: `${p.property_type_name}-id`,
  data_type: "string",
  required: false,
  is_set: false,
  from_contract: false,
  ...p,
});

const seed: EffectiveProperty[] = [
  // Declared, and a live endpoint disagrees: drift, naming the instance.
  row({
    property_type_name: "firmware-version", label: "Firmware version", is_set: true, set_value: "1.0.0", value: "1.0.0",
    reconciliation: { want: "1.0.0", told: null, is: "2.0.0", is_instance: "", is_source: "panel-ip", drift: true,
      is_origin: { kind: "collected", label: "panel-ip", summary: "Collected by panel-ip.", endpoint: "panel-ip" } },
  }),
  // Observed only: nothing declares it, so there is no want and no drift.
  row({
    property_type_name: "serial-number", label: "Serial number",
    reconciliation: { want: null, told: null, is: "SN-42", is_instance: "", is_source: "", drift: false },
  }),
  // Told only: a command set it.
  row({
    property_type_name: "video-input", label: "Video Input",
    reconciliation: { want: null, told: "dp1", is: null, is_instance: "", is_source: "", drift: false },
  }),
  // Calculated: no reconciliation, so not a row here.
  row({ property_type_name: "busy-flag", label: "Busy", value: true, source_rule: "busy", source_rule_id: "r1" }),
];

async function mount(rows: EffectiveProperty[] = seed, kind: PropertyOwnerKind = "component", name = "disp-1") {
  const server = serve({ [`/${kind}s/{name}/properties`]: { properties: rows } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const owner = kind === "system" ? { system: name } : { component: name };
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <ReconciliationPanel {...owner} />
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("ReconciliationPanel", () => {
  it("renders a want/told/is row per reconciled property, by its label", async () => {
    const { getByText } = await mount();
    expect(getByText("Firmware version")).toBeTruthy();
    expect(getByText("1.0.0")).toBeTruthy();
    expect(getByText("2.0.0")).toBeTruthy();
  });

  it("names the instance the observed value came from", async () => {
    const { getByText } = await mount();
    expect(getByText(/panel-ip/)).toBeTruthy();
  });

  it("lists a property that is only observed, with nothing wanted", async () => {
    const { getByText } = await mount();
    expect(getByText("Serial number")).toBeTruthy();
    expect(getByText("SN-42")).toBeTruthy();
  });

  it("lists a property a command told, with the told value", async () => {
    const { getByText } = await mount();
    expect(getByText("Video Input")).toBeTruthy();
    expect(getByText("dp1")).toBeTruthy();
  });

  it("leaves out a calculated property, which carries no reconciliation", async () => {
    const { queryByText, getByText } = await mount();
    expect(queryByText("Busy")).toBeNull();
    expect(getByText(/3 properties/)).toBeTruthy();
  });

  it("marks a drifting property and counts the drift", async () => {
    const { getByText, getAllByText } = await mount();
    expect(getByText(/1 drifting/)).toBeTruthy();
    expect(getAllByText("drift").length).toBe(1);
  });

  it("reads a system's properties the same way", async () => {
    const { getByText } = await mount(seed, "system", "huddle-1");
    expect(getByText("SN-42")).toBeTruthy();
  });

  it("shows the empty state when nothing is declared, observed or told", async () => {
    const { getByText } = await mount([], "component", "c2");
    expect(getByText(/nothing declared, observed or told/i)).toBeTruthy();
  });
});

const polledOrigin: ValueOriginBody = { kind: "polled", label: "ucc-rooms, poll rooms, via Meeting Platform", summary: "Read by ucc-rooms' rooms poll, via Meeting Platform, which fans each record out to the owner bound to it.", driver: "ucc-rooms", polls: ["rooms"], endpoint: "https", conduit: "Meeting Platform" };

describe("ReconciliationPanel origins (#2864)", () => {
  it("says where the observed value came from, as the server worked it out", async () => {
    const rows = [
      row({
        property_type_name: "call-state", label: "Call state",
        reconciliation: { want: null, told: null, is: "active", is_instance: "", is_source: "Meeting Platform/https", drift: false, is_origin: polledOrigin },
      }),
    ];
    const { getByTestId } = await mount(rows, "system", "boardroom");
    const o = getByTestId("value-origin");
    expect(o.textContent).toBe(polledOrigin.label);
    expect(o.getAttribute("aria-label")).toBe(polledOrigin.summary);
  });
});

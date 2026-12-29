import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Metrics from "./Metrics";
import { type MetricRow } from "../lib/metric_types";
import { useMe, type Me } from "../lib/auth";
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { serve } from "../testing/server";

// The Metrics page is a single FlatList over the /metric-types catalog: the
// numeric lane of the signal catalog, the twin of the Properties page. A metric
// type carries the numeric facts the property lane never holds (unit, precision)
// and its data type is int|float. Official rows are read-only;
// custom rows are writable only when the caller holds metric_type:*. A fake server
// answers the catalog and the caller.
const seed: MetricRow[] = [
  { name: "icmp-rtt-avg", data_type: "float", label: "ICMP RTT (avg)", unit: "ms", precision: 1, namespace: "builtin", official: true },
  { name: "cpu-load", data_type: "float", label: "CPU load", unit: "percent", namespace: "builtin", official: true },
  { name: "boot-count", written_by: { rule: "boot-count-calc", rule_id: "11111111-1111-7111-8111-111111111111" }, data_type: "int", namespace: "local", official: false },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };
// A role-scoped user holding the resource the API stamps (metric_type),
// with no wildcard to blur a wrong gate string into a pass.
const cataloger: Me = {
  user: { id: "u-cat", kind: "person" },
  person: { username: "cataloger" },
  permissions: ["metric_type:create", "metric_type:update", "metric_type:delete"], fleet_permissions: ["metric_type:create", "metric_type:update", "metric_type:delete"],
  grants: [],
};

const asides = () => document.querySelectorAll("aside[data-blade]");

// The app mounts a page once the caller is known (the route guard), and this
// page builds its New button from the caller when it mounts.
function Known(p: { children: JSX.Element }) {
  const me = useMe();
  return <Show when={me.data}>{p.children}</Show>;
}

async function mount(me: Me = admin, rows: MetricRow[] = seed) {
  const server = serve({
    "/auth/me": me,
    "/metric-types": { metric_types: rows },
    // What the blade's used-by reads ask beside the catalog.
    "/products": { products: [] },
    "/drivers": { drivers: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/system-calc-rules": { calc_rules: [] },
  });
  const r = render(() => (
    <Known><Metrics /></Known>
  ));
  await server.settle();
  return r;
}

async function openBlade(rowText: string): Promise<HTMLElement> {
  fireEvent.click(screen.getByText(rowText));
  return waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    // The blade reads the catalog itself, so its body lands a moment after it opens.
    if (/not found/i.test(el.textContent ?? "")) throw new Error("blade still reading");
    return el as HTMLElement;
  });
}

describe("Metrics page", () => {
  afterEach(() => vi.restoreAllMocks());

  // A metric a calc rule writes names its rule, linked by id, in the list and
  // on its blade (#1019).
  it("names the calc rule that writes a metric", async () => {
    await mount();
    const row = screen.getByText("boot-count").closest("tr")!;
    const link = within(row).getByRole("link", { name: "boot-count-calc" });
    expect(link.getAttribute("href")).toContain("/calc-rules?open=11111111-1111-7111-8111-111111111111");
    fireEvent.click(screen.getByText("boot-count"));
    const blade = await waitFor(() => {
      const el = document.querySelectorAll("aside[data-blade]")[0];
      if (!el) throw new Error("no blade yet");
      if (/not found/i.test(el.textContent ?? "")) throw new Error("blade still reading");
      return el as HTMLElement;
    });
    expect(within(blade).getByText(/Written by calc rule/)).toBeTruthy();
    expect(within(blade).getByRole("link", { name: "boot-count-calc" })).toBeTruthy();
  });

  it("lists the seeded metric types with their units", async () => {
    await mount();
    expect(screen.getByText("icmp-rtt-avg")).toBeInTheDocument();
    expect(screen.getByText("cpu-load")).toBeInTheDocument();
    expect(screen.getByText("boot-count")).toBeInTheDocument();
    const row = screen.getByText("icmp-rtt-avg").closest("tr")!;
    expect(within(row).getByText("ms")).toBeInTheDocument();
  });

  it("renders the label above the name in one identity cell, no Label column", async () => {
    await mount();
    const cell = screen.getByText("icmp-rtt-avg").closest("td");
    expect(cell?.textContent).toContain("ICMP RTT (avg)");
    expect(screen.getByRole("columnheader", { name: "Name" })).toBeTruthy();
    expect(screen.queryByRole("columnheader", { name: "Label" })).toBeNull();
  });

  it("shows unit, precision, and data type on the blade; an official row is read-only", async () => {
    await mount();
    const blade = await openBlade("ICMP RTT (avg)");
    expect(within(blade).getByText("float")).toBeInTheDocument();
    expect(within(blade).getByText("Unit")).toBeInTheDocument();
    expect(within(blade).getByText("ms")).toBeInTheDocument();
    expect(within(blade).getByText("Precision")).toBeInTheDocument();
    expect(within(blade).getByText("1")).toBeInTheDocument();
    // Official row: the Edit / Delete pair stays in the footer, greyed, with the
    // lock reason on each button's tooltip wrapper.
    expect(within(blade).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
  });

  it("lets a role-scoped metric_type user edit a custom row", async () => {
    await mount(cataloger);
    const blade = await openBlade("boot-count");
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });

  // #4240's fault nearby: the footer said "The operation failed." too.
  it("says only what a precision must be when Save is pressed on a bad one", async () => {
    await mount(cataloger);
    const blade = await openBlade("boot-count");
    fireEvent.click(within(blade).getByLabelText("Edit"));
    fireEvent.input(await within(blade).findByLabelText("Precision"), { target: { value: "1.5" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await within(blade).findAllByRole("alert");
    await new Promise((r) => setTimeout(r, 50));
    expect(within(blade).getAllByRole("alert").map((a) => a.textContent)).toEqual(["Precision is a whole number of decimal places."]);
  });

  it("shows New metric for an admin and for a role-scoped metric_type:create holder", async () => {
    await mount(admin);
    expect(screen.getByText("New metric")).toBeInTheDocument();
  });

  it("shows New metric under the exact resource the API stamps (metric_type)", async () => {
    await mount(cataloger);
    expect(screen.getByText("New metric")).toBeInTheDocument();
  });

  it("hides New metric from a read-only viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New metric")).toBeNull();
  });
});

// #1434 (ADR-0318): a shipped builtin row and the operator's local row of the same
// name are two rows, each listed and opened as its own namespace/key, never one
// read as the other.
describe("Metrics page, a name in two namespaces", () => {
  afterEach(() => vi.restoreAllMocks());

  const twins: MetricRow[] = [
    { id: "00000000-0000-4000-8000-0000000000b1", name: "temperature", data_type: "float", label: "Shipped temperature", unit: "celsius", namespace: "builtin", official: true },
    { id: "00000000-0000-4000-8000-0000000000b2", name: "temperature", data_type: "float", label: "Our temperature", unit: "fahrenheit", namespace: "local", official: false },
  ];

  function mountTwins(path = "/") {
    history.replaceState(null, "", path);
    return mount(admin, twins);
  }

  const bladeKey = (blade: HTMLElement) => blade.querySelector("[data-catalog-key]")?.getAttribute("data-catalog-key");

  it("lists each row under its namespace", async () => {
    await mountTwins();
    expect(screen.getByText("Shipped temperature").closest("tr")!.textContent).toContain("builtin/temperature");
    expect(screen.getByText("Our temperature").closest("tr")!.textContent).toContain("local/temperature");
  });

  it("opens the shipped row as itself though the operator's row shadows its name", async () => {
    await mountTwins();
    const blade = await openBlade("Shipped temperature");
    expect(bladeKey(blade)).toBe("builtin/temperature");
    expect(within(blade).getByText("celsius")).toBeTruthy();
  });

  it("opens a link naming the bare key as the row the search path reaches, the operator's", async () => {
    await mountTwins("/?open=temperature");
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      if (/not found/i.test(el.textContent ?? "")) throw new Error("blade still reading");
      return el as HTMLElement;
    });
    expect(bladeKey(blade)).toBe("local/temperature");
    expect(within(blade).getByText("fahrenheit")).toBeTruthy();
  });
});

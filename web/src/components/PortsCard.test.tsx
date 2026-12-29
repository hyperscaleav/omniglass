import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import PortsCard from "./PortsCard";
import { portsQuery, type Port, type PortEnd, type PortValue } from "../lib/ports";
import { useRead } from "../lib/read";
import { serve, reply } from "../testing/server";

// The Ports card on a component's page (#3808): a row per port, a column for
// each thing some port reports, what is plugged in, and nothing at all on a
// component whose driver declares no ports.

const v = (key: string, value: unknown, extra: Partial<PortValue> = {}): PortValue => ({ key, value, lane: "property", ts: "2026-12-21T00:00:00Z", ...extra });
const end = (name: string, label: string, system_label: string): PortEnd => ({ id: `id-${name}`, name, label, system_label, kind: "network-link" });
const port = (name: string, p: Partial<Port> = {}): Port => ({
  name,
  row: "port",
  type: "rj45",
  type_label: "RJ45",
  protocols: [
    { name: "network", label: "Network", fact: "link" },
    { name: "poe", label: "PoE", fact: "power" },
  ],
  presence: "live",
  state_key: "link-state",
  values: [],
  rows: [],
  plugged_in: [],
  ...p,
});

async function mount(ports: Port[] | Response) {
  const server = serve({ "/components/{name}/ports": ports instanceof Response ? () => ports : { component: "sw-1", ports } });
  const result = render(() => <PortsCard read={useRead(portsQuery, () => ["sw-1"] as const)} />);
  await server.settle();
  return result;
}

const flat = (el: Element) => el.textContent!.replace(/\s+/g, " ").trim();

describe("PortsCard", () => {
  it("draws a row per port with its state, every value it reports, its neighbor and what is plugged in", async () => {
    const q = await mount([
      port("ge1", {
        values: [v("link-state", "up"), v("link-speed", 1000, { lane: "metric", unit: "Mb/s", label: "Link speed" })],
        rows: [{ row: "neighbor", instance: "0.1.1", values: [v("lldp-neighbor-name", "cam-a")] }],
        plugged_in: [end("cam-a", "Camera", "Room A")],
      }),
      port("ge2", { values: [v("link-state", "down")], plugged_in: [end("cam-b", "Camera", "Room B")] }),
    ]);
    const card = q.getByTestId("leaf-ports");
    expect(q.getAllByRole("columnheader").map(flat)).toEqual(["Port", "Type", "State", "Plugged in", "Link speed", "Neighbor"]);
    const rows = [...card.querySelectorAll("tbody tr")].map((r) => [...r.querySelectorAll("td")].map(flat));
    expect(rows[0]).toEqual(["ge1", "RJ45", "up", "Camera (Room A)", "1000 Mb/s", "cam-a"]);
    expect(rows[1]).toEqual(["ge2", "RJ45", "down", "Camera (Room B)", "", ""]);
    expect(q.getByRole("link", { name: "Camera (Room A)" }).getAttribute("href")).toMatch(/\/components\/id-cam-a$/);
  });

  it("cuts a long neighbor name in the middle, the whole name in its tooltip", async () => {
    const name = "hq-divisible-conference-1-video-bar-1";
    const q = await mount([port("ge1", { rows: [{ row: "neighbor", instance: "0.1.1", values: [v("lldp-neighbor-name", name)] }] })]);
    const at = q.getAllByRole("columnheader").map(flat).indexOf("Neighbor");
    const cell = q.getByTestId("port-ge1").querySelectorAll("td")[at];
    expect(flat(cell)).toMatch(/^hq-.*….*video-bar-1$/);
    expect(cell.querySelector("[aria-label]")?.getAttribute("aria-label")).toBe(name);
  });

  it("shows nothing on a component with no ports", async () => {
    const q = await mount([]);
    expect(q.queryByTestId("leaf-ports")).toBeNull();
  });

  it("says when the ports could not be read", async () => {
    const q = await mount(reply({ status: 500, detail: "boom" }, 500));
    expect(flat(q.getByTestId("leaf-ports"))).toMatch(/Could not read its ports/);
  });

  it("marks a port its switch no longer reports", async () => {
    const q = await mount([port("ge9", { presence: "missing", values: [v("link-state", "down")] })]);
    expect(flat(q.getByTestId("port-ge9"))).toMatch(/missing/);
  });
});

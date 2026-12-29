import { describe, it, expect } from "vitest";
import { endText, middleText, portColumns, rowsText, stateTone, type Port, type PortEnd, type PortValue } from "./ports";

const v = (key: string, value: unknown, extra: Partial<PortValue> = {}): PortValue => ({ key, value, lane: "property", ts: "2026-12-21T00:00:00Z", ...extra });

const end = (name: string, label: string, system_label: string): PortEnd => ({ id: `id-${name}`, name, label, system_label, kind: "network-link" });

const port = (name: string, p: Partial<Port> = {}): Port => ({
  name,
  row: "port",
  type: "rj45",
  type_label: "RJ45",
  protocols: [{ name: "network", label: "Network", fact: "link" }],
  presence: "live",
  values: [],
  rows: [],
  plugged_in: [],
  ...p,
});

describe("portColumns", () => {
  it("shows a column for each value any port reports, in the order they come", () => {
    const ports = [
      port("ge1", { state_key: "link-state", values: [v("link-state", "up"), v("link-speed", 1000, { lane: "metric", unit: "Mb/s", label: "Link speed" })] }),
      port("ge2", { state_key: "link-state", values: [v("link-state", "down"), v("port-error-count", 3, { lane: "metric" })] }),
    ];
    expect(portColumns(ports).map((c) => c.id)).toEqual(["port", "type", "state", "value:link-speed", "value:port-error-count"]);
    const speed = portColumns(ports).find((c) => c.id === "value:link-speed");
    expect(speed).toMatchObject({ label: "Link speed", unit: "Mb/s" });
  });

  it("leaves out a column empty for every row", () => {
    const ports = [port("1", { row: "outlet", type: "iec-outlet", type_label: "IEC outlet", values: [] })];
    expect(portColumns(ports).map((c) => c.id)).toEqual(["port", "type"]);
  });

  it("heads the first column with what a row is, outlet on a power unit", () => {
    expect(portColumns([port("1", { row: "outlet" }), port("2", { row: "outlet" })])[0].label).toBe("Outlet");
    expect(portColumns([port("ge1"), port("1", { row: "outlet" })])[0].label).toBe("Port");
  });

  it("puts plugged in right after the state, and gives each kind of mapped row its own column", () => {
    const ports = [
      port("ge1", { rows: [{ row: "neighbor", instance: "0.1.1", values: [v("lldp-neighbor-name", "cam-a")] }] }),
      port("ge2", {
        rows: [{ row: "address", instance: "1.2.3", values: [] }],
        plugged_in: [end("cam-b", "Camera", "")],
      }),
    ];
    expect(portColumns(ports).map((c) => c.id)).toEqual(["port", "type", "plugged", "rows:neighbor", "rows:address"]);
  });

  it("names a value column by its key when it has no label", () => {
    const ports = [port("ge1", { values: [v("port-index", 1, { lane: "metric" })] })];
    expect(portColumns(ports).find((c) => c.id === "value:port-index")?.label).toBe("port-index");
  });

  it("has no column at all when there are no ports", () => {
    expect(portColumns([])).toEqual([]);
  });
});

describe("portColumns and lookup keys", () => {
  it("leaves out a value the driver only uses to look the port up", () => {
    // port-index joins a neighbor to its port; it repeats the port's number
    // and says nothing about the port, so the card has no column for it.
    const ports = [port("ge1", { values: [v("link-speed", 1000, { lane: "metric" }), v("port-index", "1", { lookup: true })] })];
    expect(portColumns(ports).map((c) => c.id)).toEqual(["port", "type", "value:link-speed"]);
  });
});

describe("middleText", () => {
  it("keeps the start and the end of a long name, an ellipsis between", () => {
    expect(middleText("hq-divisible-conference-1-video-bar-1", 24)).toBe("hq-divisibl…-video-bar-1");
    expect(middleText("hq-divisible-conference-1-video-bar-1", 24)).toHaveLength(24);
  });

  it("leaves a name that fits as it is", () => {
    expect(middleText("cam-a", 24)).toBe("cam-a");
  });
});

describe("stateTone", () => {
  it("reads up and on as good, down and off as bad, anything else as plain", () => {
    expect(stateTone("up")).toBe("good");
    expect(stateTone("on")).toBe("good");
    expect(stateTone(true)).toBe("good");
    expect(stateTone("down")).toBe("bad");
    expect(stateTone("OFF")).toBe("bad");
    expect(stateTone(false)).toBe("bad");
    expect(stateTone("testing")).toBe("plain");
    expect(stateTone(undefined)).toBe("plain");
  });
});

describe("rowsText", () => {
  it("reads one row as its first value, and many as a count", () => {
    const one = [{ row: "neighbor", instance: "0.3.1", values: [v("lldp-neighbor-name", "cam-a"), v("lldp-neighbor-port-id", "eth0")] }];
    expect(rowsText(one, port("ge3"))).toBe("cam-a");
    const many = [
      { row: "address", instance: "1.0.1", values: [] },
      { row: "address", instance: "1.0.2", values: [] },
    ];
    expect(rowsText(many, port("ge3"))).toBe("2 addresses");
  });

  it("reads one row with nothing of its own to say as a count", () => {
    expect(rowsText([{ row: "address", instance: "1.0.1", values: [] }], port("ge3"))).toBe("1 address");
  });

  it("leaves out a row value that only repeats the port's own", () => {
    // A learned address names its port by index, the value the port reports
    // as its port-index: it says nothing the row is not already under.
    const ge3 = port("ge3", { values: [v("port-index", "3")] });
    expect(rowsText([{ row: "address", instance: "1.2.30.72.4.227.34", values: [v("fdb-port", "3")] }], ge3)).toBe("1 address");
    expect(rowsText([{ row: "neighbor", instance: "0.3.1", values: [v("lldp-neighbor-port-id", "3"), v("lldp-neighbor-name", "cam-a")] }], ge3)).toBe("cam-a");
  });
});

describe("endText", () => {
  it("names a plugged-in component by its label, or its name when it has none", () => {
    const ports = [port("ge1", { plugged_in: [end("cam-a", "Camera", "Room A"), end("ap-1", "", "")] })];
    const text = endText(ports);
    expect(text(ports[0].plugged_in![0])).toBe("Camera");
    expect(text(ports[0].plugged_in![1])).toBe("ap-1");
  });

  it("tells two plugged-in components with the same label apart by their system", () => {
    const ports = [
      port("ge1", { plugged_in: [end("cam-a", "Camera", "Room A")] }),
      port("ge2", { plugged_in: [end("cam-b", "Camera", "Room B")] }),
    ];
    const text = endText(ports);
    expect(text(ports[0].plugged_in![0])).toBe("Camera (Room A)");
    expect(text(ports[1].plugged_in![0])).toBe("Camera (Room B)");
  });

  it("falls back to the name when the system does not tell them apart", () => {
    const ports = [
      port("ge1", { plugged_in: [end("cam-a", "Camera", "")] }),
      port("ge2", { plugged_in: [end("cam-b", "Camera", "")] }),
    ];
    const text = endText(ports);
    expect(text(ports[0].plugged_in![0])).toBe("Camera (cam-a)");
    expect(text(ports[1].plugged_in![0])).toBe("Camera (cam-b)");
  });
});

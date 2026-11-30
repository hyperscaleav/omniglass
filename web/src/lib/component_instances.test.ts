import { describe, it, expect, vi, afterEach } from "vitest";
import { api } from "../api/client";
import { removeInstance, expiryWords, instanceTableKeys, instanceValueText, levelsOf, missingWords, sparkLimit, sparkLines, staleTables } from "./component_instances";

describe("component instances", () => {
  it("says a table's expiry in the largest whole unit", () => {
    expect(expiryWords(7 * 86400)).toBe("7 days");
    expect(expiryWords(86400)).toBe("1 day");
    expect(expiryWords(36 * 3600)).toBe("36 hours");
    expect(expiryWords(5400)).toBe("90 minutes");
    expect(expiryWords(60)).toBe("1 minute");
  });

  // The architect's ruling of 2026-11-30 on #2910: the row leaves the list
  // at its end, said once; the table's footer already says the expiry.
  it("words a missing row with since when and when it leaves the list, and a live row not at all", () => {
    const now = Date.parse("2026-11-29T15:00:00Z");
    const missing = { presence: "missing" as const, missing_since: "2026-11-29T14:02:00Z", ends_at: "2026-12-06T14:01:00Z", expiry_seconds: 7 * 86400 };
    expect(missingWords(missing, now)).toMatch(/^Missing since [^.]+\. Leaves the list [^(]+ unless it returns\.$/);
    expect(missingWords(missing, now)).not.toContain("Ends");
    expect(missingWords({ ...missing, ends_at: undefined }, now)).toMatch(/^Missing since [^.]+\.$/);
    expect(missingWords({ presence: "live" }, now)).toBe("");
  });

  it("reads a value as its row shows it", () => {
    expect(instanceValueText("off")).toBe("off");
    expect(instanceValueText(0.1527895)).toBe("0.15");
    expect(instanceValueText(true)).toBe("true");
    expect(instanceValueText(null)).toBe("");
  });

  it("draws a property's states as steps on their levels, and a metric as its numbers", () => {
    const pts = [
      { ts: "2026-11-29T14:00:00Z", value: "on", instance: "1" },
      { ts: "2026-11-29T14:10:00Z", value: "off", instance: "1" },
      { ts: "2026-11-29T14:00:00Z", value: "on", instance: "2" },
    ];
    const s = sparkLines(pts, "property", [{ instance: "1", value: "off" }, { instance: "2", value: "on" }, { instance: "3", value: "off" }]);
    expect(s.get("1")).toEqual({ samples: [{ ts: "2026-11-29T14:00:00Z", value: 1 }, { ts: "2026-11-29T14:10:00Z", value: 0 }] });
    expect(s.get("2")).toEqual({ samples: [{ ts: "2026-11-29T14:00:00Z", value: 1 }] });
    // No change in the window: the row holds its current state across it.
    expect(s.get("3")).toEqual({ samples: [], carriedIn: 0 });
    const m = sparkLines([{ ts: "2026-11-29T14:00:00Z", value: 3.5, instance: "p1" }, { ts: "2026-11-29T14:01:00Z", value: "x", instance: "p1" }], "metric", [{ instance: "p2", value: 4 }]);
    expect(m.get("p1")).toEqual({ samples: [{ ts: "2026-11-29T14:00:00Z", value: 3.5 }] });
    // A metric has no held value: no samples is no line.
    expect(m.has("p2")).toBe(false);
    // A command's intended row is no reading.
    const told = sparkLines([{ ts: "2026-11-29T14:00:00Z", value: "off", instance: "1", provenance: "intended" }], "property", []);
    expect(told.has("1")).toBe(false);
    // Numbers held as text keep their own height.
    expect(levelsOf(["10", "2"], "property")("10")).toBe(10);
    expect(levelsOf([false, true], "property")(true)).toBe(1);
  });

  it("asks a many-row table's sparkline read for enough rows, up to the read's maximum", () => {
    expect(sparkLimit(4, "metric")).toBe(520);
    expect(sparkLimit(2, "property")).toBe(500);
    expect(sparkLimit(48, "metric")).toBe(2000);
  });

  it("names the keys drawn as tables and the stale tables", () => {
    expect([...instanceTableKeys([{ key: "outlet-state", table: true } as never, { key: "fan-speed", static: true } as never, { key: "icmp-rtt-avg" } as never])]).toEqual(["outlet-state", "fan-speed"]);
    expect(staleTables({ tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 60, read_at: "x", stale_since: "y" }, { endpoint: "snmp", poll: "b", expiry_seconds: 60, read_at: "x" }] }).map((t) => t.poll)).toEqual(["outlets"]);
  });
});

// The operator's remove is the soft DELETE (the alarm clear's precedent), not
// a custom method: the row leaves its tables, its history kept.
describe("removeInstance", () => {
  afterEach(() => vi.restoreAllMocks());
  it("deletes the instance on the component", async () => {
    const spy = vi.spyOn(api, "DELETE").mockResolvedValue({ data: undefined, error: undefined } as never);
    await removeInstance("pdu-1", "3");
    expect(spy).toHaveBeenCalledWith("/components/{name}/instances/{instance}", { params: { path: { name: "pdu-1", instance: "3" } } });
  });

  // The console removes a row from its own table read alone (the
  // architect's ruling of 2026-11-30 on #2910): each read of the table goes
  // as endpoint and poll, and a read that holds no such row is no failure
  // while another removed it.
  it("removes the row from each table read it is given, and only those", async () => {
    const spy = vi.spyOn(api, "DELETE").mockImplementation((async (_p: string, init: { params: { query?: { endpoint?: string } } }) =>
      init.params.query?.endpoint === "api" ? { data: undefined, error: { status: 404, detail: "no row" } } : { data: undefined, error: undefined }) as never);
    await removeInstance("sw-1", "ge2", [{ endpoint: "snmp", poll: "ports" }, { endpoint: "api", poll: "ports" }]);
    expect(spy).toHaveBeenCalledWith("/components/{name}/instances/{instance}", { params: { path: { name: "sw-1", instance: "ge2" }, query: { endpoint: "snmp", poll: "ports" } } });
    expect(spy).toHaveBeenCalledWith("/components/{name}/instances/{instance}", { params: { path: { name: "sw-1", instance: "ge2" }, query: { endpoint: "api", poll: "ports" } } });
  });

  it("throws when no table read removed the row", async () => {
    vi.spyOn(api, "DELETE").mockResolvedValue({ data: undefined, error: { status: 404, detail: "no row" } } as never);
    await expect(removeInstance("sw-1", "ge2", [{ endpoint: "snmp", poll: "ports" }])).rejects.toMatchObject({ status: 404 });
  });
});

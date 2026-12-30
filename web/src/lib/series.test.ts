import { describe, it, expect, vi, beforeEach } from "vitest";
import { metricBuckets, metricBucketsQuery, metricSeriesRange, metricSeriesRefresh, propertyBuckets, REFRESH_OVERLAP_MS } from "./series";
import { marked } from "../testing/server";

// The bucketed reads' request shape (#1485): a bucket is one instance, so the
// instance travels when the caller names one, the empty string included (the
// owner-level series), and is left off when it does not.
function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });
}

describe("bucketed series reads", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("sends a named instance with the resolution", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ buckets: [], covered_from: "2026-11-01T00:00:00Z" }));
    const got = await metricBuckets("systems", "room-1", "room-temperature", 24, 300, "icmp");
    expect(got.coveredFrom).toBe("2026-11-01T00:00:00Z");
    const url = new URL((fetchMock.mock.calls[0][0] as Request).url);
    expect(url.pathname).toContain("/systems/room-1/metrics/room-temperature/samples");
    expect(url.searchParams.get("resolution")).toBe("300");
    expect(url.searchParams.get("instance")).toBe("icmp");
  });

  it("sends the empty instance as asked", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ buckets: [] }));
    await metricBuckets("systems", "room-1", "room-temperature", 24, 300, "");
    const url = new URL((fetchMock.mock.calls[0][0] as Request).url);
    expect(url.searchParams.has("instance")).toBe(true);
    expect(url.searchParams.get("instance")).toBe("");
  });

  it("leaves the instance off when none is named, so the server picks the one measured", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ buckets: [] }));
    await propertyBuckets("components", "disp-1", "firmware-version", 24, 3600);
    const url = new URL((fetchMock.mock.calls[0][0] as Request).url);
    expect(url.searchParams.has("instance")).toBe(false);
  });

  it("reads the value in force at the window's start, and each bucket's held value (#1488)", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        carried_in: "on",
        covered_from: "2026-11-01T00:00:00Z",
        buckets: [{ ts: "2026-11-01T00:00:00Z", count: 0, last: null, held: "on" }],
      }),
    );
    const got = await propertyBuckets("components", "disp-1", "power", 1, 3600);
    expect(got.carriedIn).toBe("on");
    expect(got.buckets[0].held).toBe("on");
  });

  it("carries nothing in when the read names no value", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ buckets: [] }));
    expect((await propertyBuckets("components", "disp-1", "power", 1, 3600)).carriedIn).toBeNull();
  });

  it("keys two instances of one metric apart", () => {
    expect(metricBucketsQuery.keyFor("systems", "r", "m", 24, 300, "a")).not.toEqual(metricBucketsQuery.keyFor("systems", "r", "m", 24, 300, "b"));
    expect(metricBucketsQuery.keyFor("systems", "r", "m", 24, 300, "")).not.toEqual(metricBucketsQuery.keyFor("systems", "r", "m", 24, 300));
  });
});

// A metric's range read walks the cursor to the start of the range (#3111):
// every page's samples in order, the cursor handed back as served, the range
// sent as ISO instants on every page.
describe("metricSeriesRange", () => {
  const pt = (n: number) => ({ ts: new Date(n * 1000).toISOString(), value: n, provenance: "observed" });
  it("pages until the cursor is gone and returns every sample once, newest first", async () => {
    const pages: Record<string, { samples: ReturnType<typeof pt>[]; next_cursor?: string }> = {
      "": { samples: [pt(5), pt(4)], next_cursor: "c1" },
      c1: { samples: [pt(3), pt(2)], next_cursor: "c2" },
      c2: { samples: [pt(1)] },
    };
    const seen: Array<{ from: string; to: string; cursor?: string }> = [];
    const got = await metricSeriesRange("components", "x", "m", 0, 10_000, async (q) => {
      seen.push(q);
      return pages[q.cursor ?? ""];
    });
    expect(got.map((s) => s.value)).toEqual([5, 4, 3, 2, 1]);
    expect(seen.map((q) => q.cursor)).toEqual([undefined, "c1", "c2"]);
    expect(seen.every((q) => q.from === new Date(0).toISOString() && q.to === new Date(10_000).toISOString())).toBe(true);
  });
});

// A held range read refreshes with one request from its newest sample (#3111).
describe("metricSeriesRefresh", () => {
  const pt = (n: number, instance?: string) => ({ ts: new Date(n * 1000).toISOString(), value: n, provenance: "observed", instance });
  it("reads once from the newest held sample and splices what is new over the window", async () => {
    const held = [pt(5), pt(4), pt(3)];
    const seen: Array<{ from: string; to: string; cursor?: string }> = [];
    const got = await metricSeriesRefresh("components", "x", "m", held, 0, 10_000, async (q) => {
      seen.push(q);
      return { samples: [pt(7), pt(6), pt(5), pt(4), pt(3)] };
    });
    expect(seen).toHaveLength(1);
    expect(seen[0].from).toBe(new Date(0).toISOString());
    expect(got.map((s) => s.value)).toEqual([7, 6, 5, 4, 3]);
  });
  it("picks up a sample that landed late inside the overlap margin, in time order, once", async () => {
    const t = (m: number) => pt(m * 60);
    const held = [t(100), t(90), t(80)];
    const seen: Array<{ from: string }> = [];
    const got = await metricSeriesRefresh("components", "x", "m", held, 0, 10_000_000, async (q) => {
      seen.push(q);
      return { samples: [t(110), t(100), t(90), t(85)] };
    });
    expect(seen).toHaveLength(1);
    expect(Date.parse(seen[0].from)).toBe(Date.parse(t(100).ts) - REFRESH_OVERLAP_MS);
    expect(got.map((s) => s.ts)).toEqual([t(110), t(100), t(90), t(85), t(80)].map((s) => s.ts));
  });
  it("keeps two samples at one instant of different provenance, and lets a fresh read correct a held one", async () => {
    const at = (value: number, provenance: string) => ({ ts: new Date(5000).toISOString(), value, provenance });
    const got = await metricSeriesRefresh("components", "x", "m", [at(1, "observed")], 0, 10_000, async () => ({ samples: [at(2, "observed"), at(3, "derived")] }));
    expect(got.map((s) => `${s.provenance}${s.value}`)).toEqual(["observed2", "derived3"]);
  });
  it("keeps one sample per instant and instance, and drops what slid out of the range", async () => {
    const got = await metricSeriesRefresh("components", "x", "m", [pt(5, "a"), pt(1, "a")], 2000, 10_000, async () => ({ samples: [pt(5, "b"), pt(5, "a")] }));
    expect(got.map((s) => `${s.instance}${s.value}`)).toEqual(["b5", "a5"]);
  });
  it("walks the whole range when nothing is held", async () => {
    const seen: unknown[] = [];
    await metricSeriesRefresh("components", "x", "m", [], 0, 10_000, async (q) => {
      seen.push(q);
      return { samples: [] };
    });
    expect(seen).toHaveLength(1);
  });
});

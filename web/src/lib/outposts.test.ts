import { describe, it, expect, vi, beforeEach } from "vitest";
import { listOutposts, getOutpost, createOutpost, enrollOutpost, outpostStatus, releaseNotice, mismatchNotice, outpostStatusLabel, OUTPOST_DOWN_AFTER_MS, outpostFilterKeys, type Outpost } from "./outposts";
import { buildPredicate, type Chip } from "./predicate";
import { ago, freezeClock } from "../testing/clock";
import { marked } from "../testing/server";

// The data layer is the unit under test; fetch is the seam we fake, so these
// assert the request shape and the response handling without a server.
function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });
}

describe("outposts data layer", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("lists outposts and unwraps the envelope", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ outposts: [{ name: "edge-1", enrolled: true }] }),
    );
    const ns = await listOutposts();
    expect(ns).toHaveLength(1);
    expect(ns[0].name).toBe("edge-1");
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.url).toContain("/api/v1/outposts");
  });

  it("tolerates a null outposts envelope (no outposts yet)", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ outposts: null }));
    expect(await listOutposts()).toEqual([]);
  });

  it("gets an outpost by name", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ name: "edge-1", enrolled: false }));
    const n = await getOutpost("edge-1");
    expect(n.name).toBe("edge-1");
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.url).toContain("/api/v1/outposts/edge-1");
  });

  it("posts the create body and returns the created outpost", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ name: "edge-2", description: "lab", enrolled: false }, 201),
    );
    const created = await createOutpost({ name: "edge-2", description: "lab" });
    expect(created.name).toBe("edge-2");
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/outposts");
    expect(await req.json()).toMatchObject({ name: "edge-2", description: "lab" });
  });

  it("enrolls an outpost: POSTs to the :enroll custom method and returns the once-shown token", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ name: "edge-1", token: "og_secret_abc123" }),
    );
    const out = await enrollOutpost("edge-1");
    expect(out).toEqual(marked({ name: "edge-1", token: "og_secret_abc123" }));
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/outposts/edge-1:enroll");
  });

  it("throws on an error status", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "outpost name already exists" }, 409));
    await expect(createOutpost({ name: "dup" })).rejects.toBeTruthy();
  });
});

// outpostStatus derives the liveness pill client-side from last_heartbeat_at against
// the outpost-silent rule's 90s window. It is pure, so
// a fixed `now` pins the three outcomes and the exact boundary.
describe("outpostStatus", () => {
  const outpost = (last?: string): Outpost => ({ name: "n", enrolled: true, last_heartbeat_at: last, tags: {} });
  const now = Date.parse("2026-07-07T12:00:00Z");

  it("is `never` when the outpost has never heartbeated", () => {
    expect(outpostStatus(outpost(undefined), now)).toBe("never");
  });
  it("is `up` when the last heartbeat is within the down window", () => {
    const recent = new Date(now - (OUTPOST_DOWN_AFTER_MS - 1_000)).toISOString();
    expect(outpostStatus(outpost(recent), now)).toBe("up");
  });
  it("is `down` when the last heartbeat is older than the down window", () => {
    const stale = new Date(now - (OUTPOST_DOWN_AFTER_MS + 1_000)).toISOString();
    expect(outpostStatus(outpost(stale), now)).toBe("down");
  });
  it("treats the exact window boundary as still up", () => {
    const edge = new Date(now - OUTPOST_DOWN_AFTER_MS).toISOString();
    expect(outpostStatus(outpost(edge), now)).toBe("up");
  });
});

// outpostFilterKeys are the console's shared faceted search over the outposts list: name
// (substring, the default) and status (exact, derived). Matching is client-side via
// lib/predicate, exactly as the other lists drive it. The clock stands still (#3499),
// so edge-east is silent for exactly ten minutes and its status is exact.
freezeClock();
const outposts: Outpost[] = [
  { name: "edge-hq", enrolled: true, last_heartbeat_at: ago(0), tags: {} }, // up
  { name: "edge-east", enrolled: true, last_heartbeat_at: ago(10 * 60_000), tags: {} }, // down
  { name: "edge-new", enrolled: false, tags: {} }, // never
];
const matched = (chips: Chip[]): string[] => outposts.filter(buildPredicate(outpostFilterKeys, chips)).map((n) => n.name);

describe("outpostFilterKeys", () => {
  it("filters by name (substring)", () => {
    expect(matched([{ key: "name", op: "contains", values: ["east"] }])).toEqual(["edge-east"]);
  });
  it("filters by status (exact, derived)", () => {
    expect(matched([{ key: "status", op: "eq", values: ["up"] }])).toEqual(["edge-hq"]);
    expect(matched([{ key: "status", op: "eq", values: ["down"] }])).toEqual(["edge-east"]);
    expect(matched([{ key: "status", op: "eq", values: ["never"] }])).toEqual(["edge-new"]);
  });
  it("offers the status value catalog", () => {
    const byKey = Object.fromEntries(outpostFilterKeys.map((k) => [k.key, k]));
    expect(byKey.status.values!(outposts)).toEqual(["down", "never", "up", "upgrade-required"]);
  });
});

// An outpost on a version the server does not work with still checks in, but
// the server takes none of its data and the outpost holds it (#3403): its
// status is upgrade-required. A silent one is down whatever its version.
describe("outposts that need an upgrade", () => {
  const now = Date.parse("2026-07-07T12:00:00Z");
  const recent = new Date(now - 1_000).toISOString();
  const stale = new Date(now - (OUTPOST_DOWN_AFTER_MS + 1_000)).toISOString();
  const old = (last: string, release?: string): Outpost => ({
    name: "n", enrolled: true, last_heartbeat_at: last, release_version: release,
    release_refusal: "x", server_release: "v0.2.0", tags: {},
  });

  it("is `upgrade-required` when it checks in on a version that does not work", () => {
    expect(outpostStatus(old(recent, "v0.1.0"), now)).toBe("upgrade-required");
  });
  it("reads as words on a pill", () => {
    expect(outpostStatusLabel("upgrade-required")).toBe("upgrade required");
    expect(outpostStatusLabel("up")).toBe("up");
  });
  it("is still `up` when it is only a patch apart", () => {
    const patch: Outpost = { name: "n", enrolled: true, last_heartbeat_at: recent, release_version: "v0.2.0", release_mismatch: true, server_release: "v0.2.1", tags: {} };
    expect(outpostStatus(patch, now)).toBe("up");
    expect(mismatchNotice(patch)).toBe("This outpost runs v0.2.0 and the server runs v0.2.1. They still work together. Put both on the same version when you can.");
  });
  it("is `down` when it is silent, whatever its version", () => {
    expect(outpostStatus(old(stale, "v0.1.0"), now)).toBe("down");
  });
  it("says both versions, what the server does, and that the data is held", () => {
    expect(releaseNotice(old(recent, "v0.1.0"))).toBe("This outpost runs v0.1.0, which does not work with the server\'s v0.2.0. The server will not accept its data until they run compatible versions. Until then, the outpost keeps collecting and holds the data.");
    expect(releaseNotice(old(recent))).toContain("This outpost runs an older version, which does not work with the server's v0.2.0.");
  });
});

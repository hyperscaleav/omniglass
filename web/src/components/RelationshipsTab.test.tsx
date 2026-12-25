import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "../testing/render";
import RelationshipsTab from "./RelationshipsTab";
import type { RelationshipPlace } from "./RelationshipCounts";
import { uuidFor } from "../lib/testids";
import { serve, type Table } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";

// RelationshipsTab (#4036): the four parts of a component's Relationships tab
// together. What each part draws is its own test's; ComponentDetail's tests
// drive the tab on the page.
freezeClock();
const PLATFORM = uuidFor("ucc-platform");
const annex = { relationship_type: "manages", key: "ucc-room-id", value: "zr-annex-1", count: 12, first_heard_at: ago(600_000), last_heard_at: ago(40_000), keys_carried: [] };
const boardroom = {
  id: uuidFor("rel"), type: "manages", by: "hand", upstream_kind: "component", upstream: "ucc-platform", upstream_id: PLATFORM, upstream_verb: "manages",
  downstream_kind: "system", downstream: "boardroom-a", downstream_id: uuidFor("boardroom-a"), downstream_label: "Boardroom A", downstream_verb: "managed by",
  key: "ucc-room-id", value: "zr-boardroom-a", comes_through: ["values"], created_at: ago(3600_000),
};

const mount = (routes: Table, place?: RelationshipPlace) => {
  const server = serve({
    "/components/{name}/relationships": { relationships: [] },
    "/components/{name}/unmatched": { component: "x", records: [] },
    "/components/{name}/dependencies": { upstreams: [], dependents: [], hidden: 0 },
    "/components/{name}/reachability": { component: "x", endpoints: [] },
    "/dependency-proposals": { proposals: [] },
    "/components": { components: [{ id: PLATFORM, name: "ucc-platform", label: "UCC Platform", system_count: 0, actions: ["update", "link"] }] },
    "/systems": { systems: [{ id: uuidFor("boardroom-a"), name: "boardroom-a", label: "Boardroom A", member_count: 1, actions: ["update"] }] },
    "/locations": { locations: [] },
    "/views/fleet": { locations: [], systems: [] },
    "/auth/me": { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] },
    ...routes,
  });
  render(() => <RelationshipsTab id={PLATFORM} canUpdate canDecide waiting={[]} host="page" place={place} />);
  return server;
};

describe("RelationshipsTab", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    window.history.replaceState(null, "", "/");
  });

  // Both reads keep polling whichever answers first: the poll decision is one
  // reactive fact over both, so the read that landed while the other was still
  // out learns when the other lands.
  it.each([
    ["the unmatched records when they answered before the relationships did", "unmatched", [], [annex]],
    ["the relationships when they answered before the unmatched records did", "relationships", [boardroom], []],
  ] as const)("keeps polling %s", async (_, first, relationships, records) => {
    vi.useFakeTimers();
    const hits = { relationships: 0, unmatched: 0 };
    let releaseSecond = () => {};
    const second = new Promise<void>((r) => { releaseSecond = r; });
    const read = (which: "relationships" | "unmatched", body: unknown) => async () => {
      hits[which]++;
      if (which !== first && hits[which] === 1) await second;
      return body;
    };
    mount({ "/components/{name}/relationships": read("relationships", { relationships }), "/components/{name}/unmatched": read("unmatched", { component: "x", records }) });
    await vi.advanceTimersByTimeAsync(50);
    releaseSecond();
    await vi.advanceTimersByTimeAsync(50);
    // The tab and the part inside it read one answer, not two.
    expect(hits).toEqual({ relationships: 1, unmatched: 1 });
    await vi.advanceTimersByTimeAsync(5_100);
    expect(hits).toEqual({ relationships: 2, unmatched: 2 });
  });

  it("does not poll the relationships or the records of a component with neither", async () => {
    vi.useFakeTimers();
    const server = mount({});
    await vi.advanceTimersByTimeAsync(5_200);
    expect(server.callsTo("GET", `/components/${PLATFORM}/relationships`)).toHaveLength(1);
    expect(server.callsTo("GET", `/components/${PLATFORM}/unmatched`)).toHaveLength(1);
  });

  it.each([
    ["scrolls to the place a count opened when it is far down", 700, 1],
    ["leaves the page where it is when the place is in sight", 200, 0],
  ])("%s", async (_, top, times) => {
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({ top } as DOMRect);
    const scrolled = vi.fn();
    HTMLElement.prototype.scrollIntoView = scrolled;
    const server = mount({ "/components/{name}/unmatched": { component: "x", records: [annex] } }, "unmatched");
    await server.settle();
    await waitFor(() => expect(document.activeElement?.getAttribute("data-part")).toBe("unmatched"));
    expect(scrolled).toHaveBeenCalledTimes(times);
    Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
    vi.restoreAllMocks();
  });

  it("matching a record moves it from Unmatched to Relationships", async () => {
    let made = false;
    const server = mount({
      "/components/{name}/relationships": () => ({ relationships: made ? [boardroom] : [] }),
      "/components/{name}/unmatched": () => ({ component: "x", records: made ? [] : [annex] }),
      "POST /relationships": () => ((made = true), boardroom),
    });
    await server.settle();
    fireEvent.click(screen.getByTestId("unmatched-ucc-room-id-zr-annex-1"));
    const panel = await screen.findByTestId("related-panel");
    fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
    fireEvent.change(within(panel).getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("boardroom-a")}` } });
    fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1 as the one picked" }));
    await waitFor(() => expect(within(screen.getByTestId("relationships")).getByText("Boardroom A")).toBeTruthy());
    expect(screen.queryByTestId("unmatched-card")).toBeNull();
  });
});

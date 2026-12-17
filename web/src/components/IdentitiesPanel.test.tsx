import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, waitFor, within } from "../testing/render";
import IdentitiesPanel from "./IdentitiesPanel";
import {
  type ComponentRelationships,
  type Relationship,
  type UnmatchedRecords,
} from "../lib/service_records";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Location } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { ago as agoMs, freezeClock, FROZEN_NOW } from "../testing/clock";

// The Records panel on a service's page (#1389, #3633): the records it observes
// (each with what its values land on), the unmatched ones, and making a
// relationship in place. A fake API server answers the
// reads and the writes, and a write's refetch answers with the server's state
// after it, so a test sees the row move the way an operator does.
const SERVICE = uuidFor("ucc-platform");
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const now = FROZEN_NOW;
const ago = (s: number) => agoMs(s * 1000);

const observation = (value: string, downstream: string, kind: "system" | "component" = "system", label?: string): Relationship => ({
  id: uuidFor(`rel-${value}`),
  type: "observation",
  by: "hand",
  upstream_kind: "component",
  upstream: "ucc-platform",
  upstream_id: SERVICE,
  upstream_instance: value,
  upstream_verb: "observes",
  downstream_kind: kind,
  downstream,
  downstream_id: uuidFor(downstream),
  downstream_label: label,
  downstream_verb: "observed by",
  key: "ucc-room-id",
  value,
  created_at: ago(3600),
});

const bound: ComponentRelationships = {
  component: SERVICE,
  relationships: [observation("zr-boardroom-a", "boardroom-a", "system", "Boardroom A"), observation("zr-huddle-north", "huddle-north", "system", "Huddle North")],
  hidden_upstreams: 0,
  hidden_downstreams: 2,
};
const annex = {
  key: "ucc-room-id",
  value: "zr-annex-1",
  count: 12,
  first_heard_at: ago(600),
  last_heard_at: ago(40),
  keys_carried: ["meeting-active", "participant-count"],
};
const inbox: UnmatchedRecords = { component: SERVICE, records: [annex] };

const systems: System[] = [
  { id: uuidFor("boardroom-a"), name: "boardroom-a", label: "Boardroom A", member_count: 2, actions: ["update"] },
  { id: uuidFor("huddle-north"), name: "huddle-north", label: "Huddle North", member_count: 2, actions: ["update"] },
  { id: uuidFor("annex"), name: "annex", label: "Annex", member_count: 1, actions: ["update"] },
];
const components: Comp[] = [
  { id: SERVICE, name: "ucc-platform", label: "UCC platform", system_count: 0, actions: ["update"] },
  { id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1", system_count: 1, actions: ["update"] },
];
const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

const RELATIONSHIPS = "/components/{name}/relationships";
const UNMATCHED = "/components/{name}/unmatched";
const MAKE = "POST /relationships";
const END = "DELETE /relationships/{id}";

async function mount(opts: { relationships?: ComponentRelationships; unmatched?: UnmatchedRecords; canUpdate?: boolean; settle?: boolean; systems?: System[]; locations?: Location[]; routes?: Table } = {}) {
  const server = serve({
    [RELATIONSHIPS]: opts.relationships ?? bound,
    [UNMATCHED]: opts.unmatched ?? inbox,
    "/systems": { systems: opts.systems ?? systems },
    "/locations": { locations: opts.locations ?? [] },
    "/components": { components },
    "/auth/me": admin,
    ...opts.routes,
  });
  const result = render(() => <IdentitiesPanel component={SERVICE} canUpdate={opts.canUpdate ?? true} />);
  if (opts.settle ?? true) await server.settle();
  return { ...result, server };
}

type Mounted = Awaited<ReturnType<typeof mount>>;
const observedList = (q: Mounted) => q.getByTestId("observed-records");
const unmatchedList = (q: Mounted) => q.getByTestId("unmatched-records");

describe("IdentitiesPanel", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders nothing on a component that reports only on itself", async () => {
    const { queryByTestId } = await mount({ relationships: { component: SERVICE, relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 }, unmatched: { component: SERVICE, records: [] } });
    expect(queryByTestId("leaf-identities")).toBeNull();
  });

  // A codec a service observes is no service (#3633): the service the reader
  // cannot open is at the other end, and that is not this component's record.
  it("renders nothing on a component observed by a service the reader cannot open", async () => {
    const { queryByTestId, container } = await mount({
      relationships: { component: SERVICE, relationships: [], hidden_upstreams: 1, hidden_downstreams: 0 },
      unmatched: { component: SERVICE, records: [] },
    });
    expect(queryByTestId("leaf-identities")).toBeNull();
    expect(container.textContent).toBe("");
  });

  it("counts only what it observes on a service that is itself observed", async () => {
    const q = await mount({ relationships: { ...bound, hidden_upstreams: 3, hidden_downstreams: 1 } });
    expect(within(observedList(q)).getByText("and 1 more relationship you cannot see")).toBeTruthy();
    cleanup();
    const none = await mount({ relationships: { ...bound, hidden_upstreams: 3, hidden_downstreams: 0 } });
    expect(none.container.textContent).not.toContain("you cannot see");
  });

  it("lists each record with what it lands on linked, and counts the ones the caller cannot see", async () => {
    const q = await mount();
    const list = observedList(q);
    expect(within(list).getByText("zr-boardroom-a")).toBeTruthy();
    const owner = within(list).getByRole("link", { name: "Boardroom A" });
    expect(owner.getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}`);
    expect(within(list).getAllByText("ucc-room-id").length).toBe(2);
    expect(within(list).getByText("and 2 more relationships you cannot see")).toBeTruthy();
  });

  // A system is its name and its address (#2757), as everywhere a system
  // is named: the room's name linked, the location it sits at beside it, and
  // the picker's option reading the same two.
  it("names a system with the address of the room it sits at, in the list and in the picker", async () => {
    const room = { id: uuidFor("room-12-01"), name: "hq-tower-12-01", label: "Hq Tower 12 01" } as unknown as Location;
    const placed = systems.map((s) => (s.name === "boardroom-a" ? { ...s, label: "Curie", location_id: room.id, location: room.name } : s));
    const q = await mount({
      systems: placed,
      locations: [room],
      relationships: { ...bound, relationships: [observation("zr-boardroom-a", "boardroom-a", "system", "Curie"), bound.relationships![1]!] },
    });
    const row = within(observedList(q)).getByRole("link", { name: /^Curie/ });
    expect(row.getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}`);
    expect(within(row).getByText("Hq Tower 12 01", { selector: "[data-system-address]" })).toBeTruthy();
    // A system with no location has no address to add.
    expect(within(observedList(q)).queryByText("Huddle North", { selector: "[data-system-address]" })).toBeNull();
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
    const picker = q.getByLabelText("What zr-annex-1 is about");
    expect(within(picker).getByRole("option", { name: "Curie · Hq Tower 12 01" })).toBeTruthy();
    expect(within(picker).getByRole("option", { name: "Annex" })).toBeTruthy();
  });

  it("links a component to its page", async () => {
    const q = await mount({ relationships: { component: SERVICE, relationships: [observation("amp-ch-1", "panel-1", "component", "Panel 1")], hidden_upstreams: 0, hidden_downstreams: 0 } });
    expect(within(observedList(q)).getByRole("link", { name: "Panel 1" }).getAttribute("href")).toBe(`/components/${uuidFor("panel-1")}`);
  });

  it("lists an unmatched record with its count, last heard and the keys it carried", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(now);
    const q = await mount();
    const row = within(unmatchedList(q)).getByTestId("unmatched-ucc-room-id-zr-annex-1");
    expect(within(row).getByText("zr-annex-1")).toBeTruthy();
    expect(within(row).getByText("heard 12 times")).toBeTruthy();
    expect(within(row).getByText(/40s ago/)).toBeTruthy();
    expect(within(row).getByText("meeting-active")).toBeTruthy();
    expect(within(row).getByText("participant-count")).toBeTruthy();
  });

  it("says when every record has a relationship", async () => {
    const q = await mount({ unmatched: { component: SERVICE, records: [] } });
    expect(q.getByText("Every record it reported has a relationship.")).toBeTruthy();
  });

  it("says when nothing has a relationship yet but records are waiting", async () => {
    const q = await mount({ relationships: { component: SERVICE, relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 } });
    expect(q.getByText("No relationships yet.")).toBeTruthy();
    expect(within(unmatchedList(q)).getByText("zr-annex-1")).toBeTruthy();
  });

  it("relates an unmatched record in place, and the row moves to the observed ones", async () => {
    let made: Req | undefined;
    const q = await mount({
      routes: {
        [MAKE]: (req: Req) => {
          made = req;
          return observation("zr-annex-1", "annex", "system", "Annex");
        },
        [RELATIONSHIPS]: () => (made ? { ...bound, relationships: [...bound.relationships!, observation("zr-annex-1", "annex", "system", "Annex")] } : bound),
        [UNMATCHED]: () => (made ? { component: SERVICE, records: [] } : inbox),
      },
    });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
    const picker = q.getByLabelText("What zr-annex-1 is about") as HTMLSelectElement;
    // Only what the caller may update, never the service itself.
    const values = Array.from(picker.options).map((o) => o.value);
    expect(values).toContain(`system:${uuidFor("annex")}`);
    expect(values).toContain(`component:${uuidFor("panel-1")}`);
    expect(values).not.toContain(`component:${SERVICE}`);

    fireEvent.change(picker, { target: { value: `system:${uuidFor("annex")}` } });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));

    await waitFor(() => expect(made).toBeTruthy());
        expect(made!.body).toEqual({ type: "observation", upstream: SERVICE, key: "ucc-room-id", value: "zr-annex-1", downstream_kind: "system", downstream: uuidFor("annex") });
    await waitFor(() => expect(within(observedList(q)).getByRole("link", { name: "Annex" })).toBeTruthy());
    expect(q.queryByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeNull();
    expect(q.getByText("Every record it reported has a relationship.")).toBeTruthy();
  });

  it("shows a refusal in plain words and keeps the row where it was", async () => {
    const q = await mount({
      routes: { [MAKE]: () => reply({ status: 403, title: "Forbidden", detail: "Ask for system:update over the system." }, 403) },
    });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
    fireEvent.change(q.getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));

    const alert = await q.findByRole("alert");
    expect(alert.textContent).toContain("Not allowed: Ask for system:update over the system.");
    expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
  });

  it("reads the lists again when the one picked is gone", async () => {
    let refused = false;
    const q = await mount({
      routes: {
        [MAKE]: () => {
          refused = true;
          return reply({ status: 404, title: "Not Found", detail: "system not found" }, 404);
        },
        "/systems": () => ({ systems: refused ? systems.slice(0, 2) : systems }),
      },
    });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
    fireEvent.change(q.getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
    fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));

    expect((await q.findByRole("alert")).textContent).toContain("Not found: it is gone, or outside what you can see.");
    await waitFor(() => expect(q.server.callsTo("GET", "/systems").length).toBe(2));
  });

  it("ends a relationship after a confirm, and the record reads as unmatched again", async () => {
    const asked = answerConfirms(true);
    let del: string | undefined;
    const q = await mount({
      routes: {
        [END]: (req: Req) => {
          del = req.path;
          return reply(null, 204);
        },
        [RELATIONSHIPS]: () => (del ? { ...bound, relationships: [bound.relationships![1]] } : bound),
        [UNMATCHED]: () => (del ? { component: SERVICE, records: [annex, { ...annex, value: "zr-boardroom-a", count: 1 }] } : inbox),
      },
    });
    fireEvent.click(q.getByRole("button", { name: "End zr-boardroom-a" }));
    expect(asked).toHaveBeenCalled();
    await waitFor(() => expect(del).toBeTruthy());
    expect(del).toBe(`/relationships/${uuidFor("rel-zr-boardroom-a")}`);
    await waitFor(() => expect(q.getByTestId("unmatched-ucc-room-id-zr-boardroom-a")).toBeTruthy());
    expect(within(observedList(q)).queryByText("zr-boardroom-a")).toBeNull();
  });

  it("does nothing when the end is not confirmed", async () => {
    answerConfirms(false);
    const q = await mount();
    const reads = q.server.calls.length;
    fireEvent.click(q.getByRole("button", { name: "End zr-boardroom-a" }));
    await q.server.settle();
    expect(q.server.calls.length).toBe(reads);
  });

  it("offers no way to make or end one to a caller who cannot update the service", async () => {
    const q = await mount({ canUpdate: false });
    expect(q.queryByRole("button", { name: "Relate zr-annex-1" })).toBeNull();
    expect(q.queryByRole("button", { name: "End zr-boardroom-a" })).toBeNull();
    expect(within(unmatchedList(q)).getByText("zr-annex-1")).toBeTruthy();
  });
  // Both reads keep polling whichever answers first (review finding 1): the
  // poll decision is one reactive fact over both reads, so the read that
  // landed while the other was still out learns when the other lands.
  const pollsBoth = async (first: "relationships" | "unmatched", b: ComponentRelationships, u: UnmatchedRecords) => {
    vi.useFakeTimers();
    const hits = { relationships: 0, unmatched: 0 };
    let releaseSecond: (() => void) | undefined;
    const second = new Promise<void>((r) => (releaseSecond = r));
    const read = (which: "relationships" | "unmatched") => async () => {
      hits[which]++;
      if (which !== first && hits[which] === 1) await second;
      return which === "relationships" ? b : u;
    };
    await mount({ settle: false, routes: { [RELATIONSHIPS]: read("relationships"), [UNMATCHED]: read("unmatched") } });
    await vi.advanceTimersByTimeAsync(50);
    releaseSecond!();
    await vi.advanceTimersByTimeAsync(50);
    expect(hits).toEqual({ relationships: 1, unmatched: 1 });
    await vi.advanceTimersByTimeAsync(5_100);
    expect(hits.relationships).toBeGreaterThanOrEqual(2);
    expect(hits.unmatched).toBeGreaterThanOrEqual(2);
  };

  it("keeps polling the unmatched records when they answered empty before the relationships did", () =>
    pollsBoth("unmatched", bound, { component: SERVICE, records: [] }));

  it("keeps polling the relationships when they answered empty before the unmatched records did", () =>
    pollsBoth("relationships", { component: SERVICE, relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 }, inbox));

  it("offers no end on a relationship whose other end the caller cannot update, or cannot see listed", async () => {
    const q = await mount({
      relationships: { component: SERVICE, relationships: [observation("zr-boardroom-a", "boardroom-a"), observation("zr-x", "elsewhere")], hidden_upstreams: 0, hidden_downstreams: 0 },
      systems: [{ ...systems[0], actions: ["read"] }, systems[1], systems[2]],
    });
    expect(q.queryByRole("button", { name: "End zr-boardroom-a" })).toBeNull();
    expect(q.queryByRole("button", { name: "End zr-x" })).toBeNull();
  });

  it("says one already gone in its own words, and reads the lists again", async () => {
    answerConfirms(true);
    const q = await mount({
      routes: { [END]: () => reply({ status: 404, title: "Not Found", detail: "relationship not found" }, 404) },
    });
    fireEvent.click(q.getByRole("button", { name: "End zr-boardroom-a" }));
    expect((await q.findByRole("alert")).textContent).toContain("This relationship is already gone, or its other end is outside what you can see.");
    await waitFor(() => expect(q.server.callsTo("GET", `/components/${SERVICE}/relationships`).length).toBe(2));
  });

  it("asks for observations only, so a component the service manages is not counted as a record", async () => {
    const q = await mount();
    const asked = q.server.callsTo("GET", `/components/${SERVICE}/relationships`);
    expect(asked.length).toBeGreaterThan(0);
    for (const call of asked) expect(call.query).toBe("?type=observation");
  });

  it("ties the Relate button to its picker by an id that survives a value with spaces", async () => {
    const q = await mount({ unmatched: { component: SERVICE, records: [{ ...annex, value: "zr room 1" }] } });
    const trigger = q.getByRole("button", { name: "Relate zr room 1" });
    fireEvent.click(trigger);
    const controls = trigger.getAttribute("aria-controls")!;
    expect(controls).not.toMatch(/\s/);
    expect(document.getElementById(controls)).toBe(q.getByTestId("relate-row-zr room 1"));
  });
});

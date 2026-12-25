import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, screen, waitFor, within } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import UnmatchedCard from "./UnmatchedRecords";
import { type Relationship, subjectRelationshipsQuery } from "../lib/relationships";
import { type UnmatchedRecords } from "../lib/service_records";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Location } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { revalidated } from "../lib/read";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { ago as agoMs, freezeClock } from "../testing/clock";

// The Relationships card on a component's or a system's page (#3633, #3739,
// #4036): one table for every way of being joined, the same on both pages, one
// row per thing per way, End and Manage in the side panel a row opens, and only
// the way to add one on a quiet page. A fake API server answers the reads and the
// writes, and a write's refetch answers with the server's state after it, so a
// test sees the row move the way an operator does.
freezeClock();
const ago = (s: number) => agoMs(s * 1000);

const PLATFORM = uuidFor("ucc-platform");
const CODEC = uuidFor("codec-1");
const BOOKING = uuidFor("booking-calendar");

type Body = { relationships: Relationship[] };

const rel = (value: string, over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor(`rel-${over.type ?? "manages"}-${over.downstream ?? "codec-1"}-${value}`),
    type: "manages",
    by: "hand",
    upstream_kind: "component",
    upstream: "ucc-platform",
    upstream_label: "UCC Platform",
    upstream_id: PLATFORM,
    upstream_instance: value,
    upstream_verb: "manages",
    downstream_kind: "component",
    downstream: "codec-1",
    downstream_id: CODEC,
    downstream_verb: "managed by",
    key: "ucc-device-id",
    value,
    comes_through: ["values", "commands"],
    created_at: ago(3600),
    ...over,
  }) as Relationship;
const onSystem = (value: string, name: string, label?: string, over: Partial<Relationship> = {}) =>
  rel(value, { key: "ucc-room-id", downstream_kind: "system", downstream: name, downstream_id: uuidFor(name), downstream_label: label, upstream_label: undefined, ...over });
// A booking service's calendar for a system: a schedules row, values only.
const booked = (value: string, name: string, label?: string, over: Partial<Relationship> = {}) =>
  rel(value, {
    type: "schedules",
    upstream: "booking-calendar",
    upstream_label: "Booking Calendar",
    upstream_id: BOOKING,
    upstream_verb: "schedules",
    downstream_verb: "scheduled by",
    key: "room-calendar-id",
    downstream_kind: "system",
    downstream: name,
    downstream_id: uuidFor(name),
    downstream_label: label,
    comes_through: ["values"],
    ...over,
  });

const annex = { relationship_type: "manages", key: "ucc-room-id", value: "zr-annex-1", count: 12, first_heard_at: ago(600), last_heard_at: ago(40), keys_carried: ["meeting-active", "participant-count"] };
const inbox = (...records: object[]): UnmatchedRecords => ({ component: PLATFORM, records: records as UnmatchedRecords["records"] });

const systems: System[] = [
  { id: uuidFor("boardroom-a"), name: "boardroom-a", label: "Boardroom A", member_count: 2, actions: ["update"] },
  { id: uuidFor("annex"), name: "annex", label: "Annex", member_count: 1, actions: ["update"] },
];
const components: Comp[] = [
  { id: PLATFORM, name: "ucc-platform", label: "UCC Platform", system_count: 0, actions: ["update", "link"] },
  { id: CODEC, name: "codec-1", label: "Codec 1", system_count: 1, actions: ["update", "link"] },
  { id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1", system_count: 1, actions: ["update", "link"] },
  { id: BOOKING, name: "booking-calendar", label: "Booking Calendar", system_count: 0, actions: ["update", "link"] },
];
// The same components to someone who may update none of them.
const readOnly: Comp[] = components.map((c) => ({ ...c, actions: ["read"] }));
const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

const COMPONENT_RELS = "/components/{name}/relationships";
const SYSTEM_RELS = "/systems/{name}/relationships";
const UNMATCHED = "/components/{name}/unmatched";
const MAKE = "POST /relationships";
const END = "DELETE /relationships/{id}";

async function mount(opts: {
  kind?: "component" | "system";
  id?: string;
  rels?: Body;
  systemRels?: Body;
  unmatched?: UnmatchedRecords;
  canUpdate?: boolean;
  settle?: boolean;
  systems?: System[];
  components?: Comp[];
  locations?: Location[];
  routes?: Table;
} = {}) {
  const kind = opts.kind ?? "component";
  const server = serve({
    [COMPONENT_RELS]: { component: "x", ...(opts.rels ?? { relationships: [] }) },
    [SYSTEM_RELS]: { system: "x", ...(opts.systemRels ?? { relationships: [] }) },
    [UNMATCHED]: opts.unmatched ?? inbox(),
    "/systems": { systems: opts.systems ?? systems },
    "/locations": { locations: opts.locations ?? [] },
    "/components": { components: opts.components ?? components },
    "/auth/me": admin,
    "/components/{name}/dependencies": { component: "x", upstreams: [], dependents: [], hidden: 0 },
    "/components/{name}/reachability": { component: "x", endpoints: [] },
    "/views/fleet": { locations: [], systems: [] },
    // The side panel's reads: nothing reported unless a test says otherwise.
    "/components/{name}/reported/values": { component: "x", values: [], total: 0 },
    "/components/{name}/reported/events": { component: "x", events: [], more: false },
    "/components/{name}/reported/logs": { component: "x", logs: [], more: false },
    ...opts.routes,
  });
  const id = opts.id ?? (kind === "system" ? uuidFor("boardroom-a") : PLATFORM);
  // A component's tab draws both (#4036): the cards, and its unmatched records.
  const result = render(() => (
    <>
      <RelationshipsPanel kind={kind} id={id} canUpdate={opts.canUpdate ?? true} host="page" />
      {kind === "component" ? <UnmatchedCard id={id} canUpdate={opts.canUpdate ?? true} waiting={[]} host="page" /> : null}
    </>
  ));
  if (opts.settle ?? true) await server.settle();
  return { ...result, server };
}

type Mounted = Awaited<ReturnType<typeof mount>>;
const row = (q: Mounted, r: Relationship) => q.getByTestId(`relationship-${r.id}`);
// What an element reads on a wide page: jsdom has no layout, so the line a narrow
// one puts under the name is left out.
const flat = (el: Element) => {
  const wide = el.cloneNode(true) as Element;
  for (const x of wide.querySelectorAll("[data-testid=under]")) x.remove();
  return wide.textContent!.replace(/\s+/g, " ").trim();
};
// The lines of a Matched on cell.
const lines = (el: Element) => [...within(el as HTMLElement).getByTestId("matched-on").children].map(flat);
// A row's cell under a column's heading, and how the row is joined to this page.
const cell = (el: Element, col: string) => cells(el)[[...el.closest("table")!.querySelectorAll("th")].map(flat).indexOf(col)];
const how = (el: Element) => cell(el, "Relationship");
const cells = (el: Element) => [...el.querySelectorAll("td")].map(flat);
const heads = (q: Mounted) => q.getAllByRole("columnheader").map(flat);
// The Unmatched card is drawn only when there are unmatched records.
const showUnmatched = async (q: Mounted) => {
  await waitFor(() => expect(q.getByTestId("unmatched-records")).toBeTruthy());
};
const things = (q: { getByTestId: (id: string) => HTMLElement }) => [...q.getByTestId("relationships").querySelectorAll("tbody tr")];
// Enough other rows for the card to have a search box (#4036).
const others = Array.from({ length: 6 }, (_, i) => onSystem(`other-${i}`, `other-${i}`, `Other ${i}`));
const search = (q: Mounted, card = "relationships") => q.getByRole("searchbox", { name: `Search ${card}` });
// A row opens its side panel: by its button here, and by the whole row in the
// tests of the click itself. The panel is portaled, so it is read from screen.
const openPanel = async (q: Mounted, r: Relationship) => {
  fireEvent.click(within(row(q, r)).getByRole("button", { name: /: what it reports$/ }));
  return await screen.findByTestId("related-panel");
};
// An unmatched record opens its own panel, which holds Manage.
const openUnmatched = async (q: Mounted, value = "zr-annex-1", key = "ucc-room-id") => {
  await showUnmatched(q);
  fireEvent.click(q.getByTestId(`unmatched-${key}-${value}`));
  return await screen.findByTestId("related-panel");
};

describe("RelationshipsPanel", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  // The card (#3739): one card per type, tabs for Systems, Components and
  // Unmatched, a table of one row per thing with its name, location, record, what
  // comes through, and a badge.
  describe("the card", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const codec = rel("dev-42", { downstream_label: "Codec 1" });

    it("is one card, one row per thing, and a column says how each is joined", async () => {
      const q = await mount({ rels: { relationships: [codec, boardroom] } });
      expect(within(q.getByTestId("relationships")).getByText("Relationships")).toBeTruthy();
      const rows = things(q);
      expect(rows).toHaveLength(1); // the Systems tab; the Components tab is the other
      expect(flat(rows[0]!)).toMatch(/^Boardroom A/);
      expect(how(rows[0]!)).toBe("manages");
      fireEvent.click(q.getByRole("tab", { name: /^Components/ }));
      expect(flat(row(q, codec))).toMatch(/^Codec 1/);
      expect(how(row(q, codec))).toBe("manages");
    });

    it("says it from this page's side, as the API words it", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [codec] } });
      expect(how(row(q, codec))).toBe("managed by");
    });

    it("has columns for the name, the place, how it is joined, the record and what comes through it", async () => {
      const live = { ...codec, presence: "live", last_reported_at: ago(5) } as Relationship;
      const hq = { id: uuidFor("hq"), name: "hq", label: "Headquarters" } as unknown as Location;
      const placed = components.map((c) => (c.id === PLATFORM ? { ...c, location_id: hq.id } : c));
      const q = await mount({ id: CODEC, rels: { relationships: [live] }, components: placed, locations: [hq] });
      expect(heads(q)).toEqual(["Name", "Location", "Relationship", "Record", "Comes through"]);
      const [name, where, , record, through] = cells(row(q, live));
      expect(where).toBe("Headquarters");
      expect(name).toBe("UCC Platform");
      expect(record).toBe("dev-42");
      expect(through).toBe("Values and commands");
      cleanup();
      // A column with nothing in it is not drawn: a cloud platform has no location.
      const nowhere = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(heads(nowhere)).toEqual(["Name", "Relationship", "Record", "Comes through"]);
    });

    it("keeps its tabs and panel in place when the card refreshes, and the count still updates", async () => {
      let rels = [codec, boardroom];
      const q = await mount({ routes: { [COMPONENT_RELS]: () => ({ component: "x", relationships: rels }) } });
      const tab = q.getByRole("tab", { name: /^Components/ });
      const other = q.getByRole("tab", { name: /^Systems/ });
      fireEvent.click(tab);
      const table = await waitFor(() => {
        const t = q.getByTestId("relationships").querySelector("table")!;
        expect(t).toBeTruthy();
        return t;
      });
      tab.focus();
      // A refresh with the same counts: the same elements, focus kept.
      await revalidated([subjectRelationshipsQuery.keyFor("component", PLATFORM)]);
      expect(q.getByRole("tab", { name: /^Components/ })).toBe(tab);
      expect(q.getByRole("tab", { name: /^Systems/ })).toBe(other);
      expect(document.activeElement).toBe(tab);
      expect(q.getByTestId("relationships").querySelector("table")).toBe(table);
      // A refresh where a count changes: the tab stays, its label updates.
      rels = [codec, rel("dev-43", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" }), boardroom];
      await revalidated([subjectRelationshipsQuery.keyFor("component", PLATFORM)]);
      await waitFor(() => expect(tab.textContent).toBe("Components (2)"));
      expect(q.getByRole("tab", { name: /^Components/ })).toBe(tab);
      expect(document.activeElement).toBe(tab);
    });

    it("has tabs that count every row the reader can view, draws a tab only when it has rows, and no bar for one kind", async () => {
      const both = await mount({ rels: { relationships: [codec, boardroom, ...others] } });
      expect(both.getByRole("tab", { name: "Systems (7)" })).toBeTruthy();
      expect(both.getByRole("tab", { name: "Components (1)" })).toBeTruthy();
      expect(both.queryByRole("tab", { name: /^Unmatched/ })).toBeNull();
      // The search narrows the table, never the count on a tab.
      fireEvent.input(search(both), { target: { value: "boardroom" } });
      expect(both.getByRole("tab", { name: "Components (1)" })).toBeTruthy();
      cleanup();
      const one = await mount({ rels: { relationships: [boardroom] } });
      expect(one.queryByRole("tablist")).toBeNull();
      expect(flat(one.getByTestId("relationships").querySelector("tbody")!)).toContain("Boardroom A");
    });

    it("has an Unmatched card of its own only when there are unmatched records, with their count (#4036)", async () => {
      const none = await mount({ rels: { relationships: [boardroom, codec] } });
      expect(none.queryByTestId("unmatched-card")).toBeNull();
      cleanup();
      const some = await mount({ rels: { relationships: [boardroom, codec] }, unmatched: inbox(annex) });
      expect(some.queryByRole("tab", { name: /^Unmatched/ })).toBeNull();
      expect(within(some.getByTestId("unmatched-card")).getByText("Unmatched (1)")).toBeTruthy();
      expect(within(some.getByTestId("unmatched-card")).getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
    });

    it("shows Unmatched only to someone who may update the managing component, and never reads it for anyone else", async () => {
      const q = await mount({ canUpdate: false, rels: { relationships: [boardroom] }, unmatched: inbox(annex) });
      expect(q.queryByTestId("unmatched-card")).toBeNull();
      expect(q.queryByTestId("unmatched-records")).toBeNull();
      expect(q.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
      cleanup();
      const only = await mount({ canUpdate: false, unmatched: inbox(annex) });
      expect(only.container.textContent).toBe("");
    });

    it("has no count line, and says nothing of what the reader cannot see", async () => {
      const q = await mount({ rels: { relationships: [boardroom] }, unmatched: inbox(annex) });
      expect(q.container.textContent).not.toMatch(/\d+ managed|\d+ unmatched|more you cannot see|hidden/);
    });

    it("has a search over name, label, location and record, and over the unmatched record", async () => {
      const room = { id: uuidFor("hq"), name: "hq", label: "Hq Tower" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "annex" ? { ...s, location_id: room.id } : s));
      const annexRel = onSystem("zr-annex-1", "annex", "Annex");
      const lost = Array.from({ length: 6 }, (_, i) => ({ ...annex, key: "ucc-device-id", value: `lost-${i}` }));
      const q = await mount({ rels: { relationships: [boardroom, annexRel, ...others] }, systems: placed, locations: [room], unmatched: inbox(annex, ...lost) });
      const names = () => things(q).map((r) => flat(r));
      fireEvent.input(search(q), { target: { value: "hq tower" } });
      expect(names()).toHaveLength(1);
      expect(names()[0]).toMatch(/^Annex/);
      fireEvent.input(search(q), { target: { value: "zr-boardroom-a" } });
      expect(names()[0]).toMatch(/^Boardroom A/);
      fireEvent.input(search(q), { target: { value: "nothing like it" } });
      expect(q.getByTestId("relationships").textContent).toContain("Nothing matches.");
      // The unmatched records have a search of their own.
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
      fireEvent.input(search(q, "Unmatched"), { target: { value: "ucc-room-id" } });
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
      expect(q.queryByTestId("unmatched-ucc-device-id-lost-1")).toBeNull();
      fireEvent.input(search(q, "Unmatched"), { target: { value: "nothing like it" } });
      expect(q.getByTestId("unmatched-card").textContent).toContain("Nothing matches.");
    });

    it("tells two things with one label apart by their full paths, root first", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const sites = ["Hq", "Regional 01"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label, parent_id: campus.id }) as unknown as Location);
      const huddles = sites.map((site) => ({ ...systems[0]!, id: uuidFor(`h-${site.name}`), name: `h-${site.name}`, label: "Huddle 1", location_id: site.id }));
      const bars: Comp[] = huddles.map((s) => ({ id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update", "link"] }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], components: [...components, ...bars], locations: [campus, ...sites] });
      expect(flat(row(q, rels[0]!))).toContain("Campus / Hq / Huddle 1");
      expect(flat(row(q, rels[1]!))).toContain("Campus / Regional 01 / Huddle 1");
      expect(flat(row(q, rels[0]!))).not.toMatch(/bar-h-/);
    });

    it("says the whole path of a system, searches any step of it, and sorts on it", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const tower = { id: uuidFor("tower"), name: "tower", label: "Tower", parent_id: campus.id } as unknown as Location;
      const annexSite = { id: uuidFor("annex-site"), name: "annex-site", label: "Annex Site", parent_id: campus.id } as unknown as Location;
      const placed = systems.map((s) => ({ ...s, location_id: s.name === "annex" ? annexSite.id : tower.id }));
      const q = await mount({ rels: { relationships: [boardroom, onSystem("zr-annex-1", "annex", "Annex"), ...others] }, systems: placed, locations: [campus, tower, annexSite] });
      expect(flat(row(q, boardroom))).toContain("Campus / Tower");
      fireEvent.input(search(q), { target: { value: "campus" } });
      expect(things(q).map(flat).join(" ")).toContain("Boardroom A");
      fireEvent.input(search(q), { target: { value: "annex site" } });
      expect(things(q)).toHaveLength(1);
      fireEvent.input(search(q), { target: { value: "" } });
      // The column sorts by the whole path: "Campus / Annex Site" before "Campus / Tower".
      fireEvent.click(q.getByRole("button", { name: "Location" }));
      const order = things(q).map(flat);
      expect(order.findIndex((l) => l.includes("Campus / Annex Site"))).toBeLessThan(order.findIndex((l) => l.includes("Campus / Tower")));
    });

    it("tells the path in the side panel, where there is room for all of it", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const placed = systems.map((s) => ({ ...s, location_id: campus.id }));
      const q = await mount({ rels: { relationships: [boardroom] }, systems: placed, locations: [campus] });
      await openPanel(q, boardroom);
      expect(screen.getByTestId("related-where").textContent).toBe("Campus");
    });

    it("words a booking from each side, with only values coming through", async () => {
      const room = booked("cal-boardroom-a", "boardroom-a", "Boardroom A");
      const q = await mount({ id: BOOKING, rels: { relationships: [room] } });
      expect(how(row(q, room))).toBe("schedules");
      expect(cell(row(q, room), "Comes through")).toBe("Values");
      cleanup();
      const onRoom = await mount({ kind: "system", systemRels: { relationships: [room, onSystem("zr-boardroom-a", "boardroom-a")] } });
      expect(things(onRoom).map(how)).toEqual(["scheduled by", "managed by"]);
    });

    it("puts what this one relies on first, then the rest, and a thing joined in two ways on a row for each (#4036)", async () => {
      const up = rel("dev-1", { upstream: "outer", upstream_label: "Outer Platform", upstream_id: uuidFor("outer"), downstream: "ucc-platform", downstream_id: PLATFORM });
      const runs = rel("dev-42", { downstream_label: "Codec 1" });
      const books = rel("cal-42", { type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_label: "Codec 1", key: "room-calendar-id" });
      const q = await mount({ rels: { relationships: [books, runs, up] } });
      expect(things(q).map((r) => [flat(r.querySelector("button")!), how(r), cell(r, "Record")])).toEqual([
        ["Outer Platform", "managed by", "dev-1"],
        ["Codec 1", "manages", "dev-42"],
        ["Codec 1", "schedules", "cal-42"],
      ]);
    });

    it("has no End or Manage on a row: End is in the side panel, at its foot", async () => {
      const panelRel = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [panelRel] }, unmatched: inbox(annex) });
      expect(q.queryByRole("button", { name: /^(End|Manage|Relate)\b/ })).toBeNull();
      await showUnmatched(q);
      expect(q.queryByRole("button", { name: /^(End|Manage|Relate)\b/ })).toBeNull();
      const panel = await openPanel(q, panelRel);
      const rail = screen.getByRole("dialog").querySelector("footer")!;
      expect(within(rail as HTMLElement).getByRole("button", { name: "End: Manages Panel 1" })).toBeTruthy();
      expect(within(panel).queryByRole("button", { name: /^(End|Manage)\b/ })).toBeNull();
    });

    it("gives a viewer's panel no End and no empty rail", async () => {
      const q = await mount({ canUpdate: false, rels: { relationships: [codec] }, components: readOnly });
      await openPanel(q, codec);
      expect(screen.queryByRole("button", { name: /^(End|Manage)\b/ })).toBeNull();
      expect(screen.getByRole("dialog").querySelector("footer")).toBeNull();
    });
  });

  describe("on a codec", () => {
    const managed = rel("dev-42", { last_reported_at: ago(120) });

    it("is one row for the managing component, and the panel says how they are joined and links the thing's page", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
      expect(things(q)).toHaveLength(1);
      expect(how(row(q, managed))).toBe("managed by");
      // The name is not a second target: the link to its page is in the panel.
      expect(within(row(q, managed)).queryByRole("link")).toBeNull();
      const panel = await openPanel(q, managed);
      expect(within(panel).getByTestId("related-line").textContent).toBe("Managed by UCC Platform");
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${CODEC}?tab=relationships`);
    });

    it("shows the record in its column and in the panel", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
      expect(cell(row(q, managed), "Record")).toBe("dev-42");
      const panel = await openPanel(q, managed);
      expect(within(panel).getByTestId(`related-rel-${managed.id}`).textContent).toContain("ID in UCC Platform: dev-42");
    });

    it("keeps one row for a thing known by two records, both in the record column, a line each in the panel", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id" });
      const q = await mount({ id: CODEC, rels: { relationships: [managed, byRoom] } });
      expect(things(q)).toHaveLength(1);
      expect(cell(row(q, managed), "Record")).toBe("dev-42, zr-9");
      const section = within(await openPanel(q, managed)).getByTestId("related-relationships");
      const lines = [...section.querySelectorAll("li")].map(flat);
      expect(lines).toHaveLength(2);
      expect(lines.find((l) => l.includes("dev-42"))).toBeTruthy();
      expect(lines.find((l) => l.includes("zr-9"))).toBeTruthy();
    });

    it("says nothing about time on a row that is fresh, nor in its panel", async () => {
      const live = rel("dev-42", { last_reported_at: ago(7), presence: "live" });
      const q = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(within(row(q, live)).queryByTestId("freshness")).toBeNull();
      const panel = await openPanel(q, live);
      expect(within(panel).queryByTestId("freshness")).toBeNull();
      expect(panel.textContent).not.toMatch(/7s|last reported/i);
    });

    it("wears the worst of the relationships it holds", async () => {
      const gone = rel("dev-42", { last_reported_at: ago(900), presence: "missing", missing_since: ago(300) });
      const fine = rel("zr-9", { key: "ucc-room-id", presence: "live", last_reported_at: ago(5) });
      const q = await mount({ id: CODEC, rels: { relationships: [gone, fine] } });
      expect(things(q)).toHaveLength(1);
      expect(within(row(q, gone)).getByTestId("freshness").textContent).toBe("missing 5m");
    });

    it("says how long a record has been missing, in the warning tone", async () => {
      const gone = rel("dev-42", { last_reported_at: ago(900), presence: "missing", missing_since: ago(300) });
      const q = await mount({ id: CODEC, rels: { relationships: [gone] } });
      expect(within(row(q, gone)).getByTestId("freshness").textContent).toBe("missing 5m");
      expect(within(row(q, gone)).getByTestId("freshness").className).toContain("text-warning");
    });

    it("says not reported yet for one never reported", async () => {
      const never = rel("dev-43", { presence: "never_reported" });
      const n = await mount({ id: CODEC, rels: { relationships: [never] } });
      expect(flat(row(n, never))).toContain("not reported yet");
    });

    it("marks a row late when its managing component has gone quiet, and says so", async () => {
      const unknown = rel("dev-42", { last_reported_at: ago(120), presence: "unknown" });
      const q = await mount({ id: CODEC, rels: { relationships: [unknown] } });
      const mark = within(row(q, unknown)).getByTestId("freshness");
      expect(mark.textContent).toBe("2m");
      expect(mark.getAttribute("aria-label")).toContain("UCC Platform has gone quiet");
      cleanup();
      const none = rel("dev-43", { presence: "unknown" });
      const n = await mount({ id: CODEC, rels: { relationships: [none] } });
      expect(flat(row(n, none))).toContain("not reported yet");
    });

    it("says once on the managing component's own page that it has gone quiet, not on every row", async () => {
      const a = rel("dev-42", { last_reported_at: ago(300), presence: "unknown" });
      const b = onSystem("R-1", "annex", "Annex", { last_reported_at: ago(240), presence: "unknown" });
      const q = await mount({ rels: { relationships: [a, b] } });
      const panel = within(q.getByTestId("relationships"));
      expect(panel.getAllByTestId("freshness")).toHaveLength(1);
      expect(panel.getByTestId("service-quiet").textContent).toContain("This component has gone quiet");
      expect(panel.getByTestId("freshness").textContent).toBe("4m");
      cleanup();
      const ok = await mount({ rels: { relationships: [rel("dev-42", { last_reported_at: ago(7), presence: "live" })] } });
      expect(ok.queryByTestId("service-quiet")).toBeNull();
    });

    it("says nothing about time on a schedules row unless it is missing or never reported", async () => {
      const live = booked("cal-1", "boardroom-a", "Boardroom A", { presence: "unknown" });
      const q = await mount({ kind: "system", systemRels: { relationships: [live] } });
      expect(flat(row(q, live))).not.toMatch(/reported|missing|heard|\d+m/);
      cleanup();
      const gone = booked("cal-1", "boardroom-a", "Boardroom A", { presence: "missing" });
      const m = await mount({ kind: "system", systemRels: { relationships: [gone] } });
      expect(within(row(m, gone)).getByText("missing").className).toContain("text-warning");
    });

    it("asks for every type at once, not one", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
      for (const call of q.server.callsTo("GET", `/components/${CODEC}/relationships`)) expect(call.query).toBe("");
    });

    it("leaves out a relationship of a type that is not its own", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed, rel("x", { type: "power" })] } });
      expect(things(q)).toHaveLength(1);
    });

    it("ends one of two records after a confirm, and the other stays", async () => {
      const asked = answerConfirms(true);
      const byRoom = rel("zr-9", { key: "ucc-room-id" });
      let del: string | undefined;
      const q = await mount({
        id: CODEC,
        rels: { relationships: [managed, byRoom] },
        routes: {
          [END]: (req: Req) => {
            del = req.path;
            return reply(null, 204);
          },
          [COMPONENT_RELS]: () => ({ component: "x", relationships: del ? [managed] : [managed, byRoom] }),
        },
      });
      expect(q.queryByRole("button", { name: /^End/ })).toBeNull();
      await openPanel(q, managed);
      fireEvent.click(screen.getByRole("button", { name: "End: Managed by UCC Platform, record zr-9" }));
      await waitFor(() => expect(del).toBe(`/relationships/${byRoom.id}`));
      expect(asked.mock.calls[0]![0]).toContain('End "Managed by UCC Platform"?');
      expect(asked.mock.calls[0]![0]).toContain("Commands can no longer be sent through it");
      await waitFor(() => expect(cell(row(q, managed), "Record")).toBe("dev-42"));
      expect(screen.getByTestId(`related-rel-${managed.id}`)).toBeTruthy();
    });
  });

  describe("on a system", () => {
    const SYS = uuidFor("boardroom-a");
    const managed = onSystem("R-415A", "boardroom-a", undefined, { last_reported_at: ago(120) });

    it("names the managing component first, with a badge for how it is joined", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [managed] } });
      expect(flat(row(q, managed))).toMatch(/^ucc-platform/);
      expect(how(row(q, managed))).toBe("managed by");
      // The managing component is a link in the panel, beside the thing this page is.
      await openPanel(q, managed);
      expect(screen.getByTestId("related-manager").getAttribute("href")).toBe(`/components/${PLATFORM}?tab=relationships`);
    });

    it("names the managing component by its label when it has one", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [{ ...managed, upstream_label: "Meeting Platform" }] } });
      expect(flat(row(q, managed))).toMatch(/^Meeting Platform/);
    });

    it("never asks for unmatched records", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [managed] } });
      expect(q.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
    });

    it("can end one when the caller may update the system and the managing component", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [managed] } });
      await openPanel(q, managed);
      expect(screen.getByRole("button", { name: "End: Managed by ucc-platform" })).toBeTruthy();
    });
  });

  describe("on a managing component", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const annexRel = onSystem("zr-annex-1", "annex", "Annex");
    const bound: Body = { relationships: [boardroom, onSystem("zr-huddle-north", "huddle-north", "Huddle North")] };

    it("lists each thing with a badge, and counts on the tabs", async () => {
      const q = await mount({ rels: { relationships: [...bound.relationships, rel("dev-42")] } });
      expect(flat(row(q, boardroom))).toMatch(/^Boardroom A/);
      expect(how(row(q, boardroom))).toBe("manages");
      expect(q.getByRole("tab", { name: "Systems (2)" })).toBeTruthy();
      expect(q.getByRole("tab", { name: "Components (1)" })).toBeTruthy();
      await openPanel(q, boardroom);
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}`);
    });

    it("lists systems and components in a tab each, one not mixed into the other", async () => {
      const codec = rel("dev-42", { downstream_label: "Codec 1" });
      const q = await mount({ rels: { relationships: [codec, onSystem("zr-huddle-north", "huddle-north", "Huddle North"), rel("zr-9", { key: "ucc-room-id", downstream_label: "Codec 1" }), boardroom] } });
      const lines = () => things(q).map(flat);
      expect(lines()).toEqual([expect.stringMatching(/^Boardroom A/), expect.stringMatching(/^Huddle North/)]);
      // Two records of one component are one row, and one is counted.
      fireEvent.click(q.getByRole("tab", { name: "Components (1)" }));
      await waitFor(() => expect(lines()).toEqual([expect.stringMatching(/^Codec 1/)]));
      expect(how(things(q)[0]!)).toBe("manages");
      expect(q.getByRole("tab", { name: "Systems (2)" })).toBeTruthy();
    });

    it("lists components that share a label in the order of the systems they are in", async () => {
      const huddles = ["Huddle 2", "Huddle 10", "Huddle 1"].map((label) => ({ ...systems[0]!, id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update", "link"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], components: [...components, ...bars] });
      const lines = things(q).map(flat);
      expect(lines.map((l) => /Huddle \d+/.exec(l)?.[0])).toEqual(["Huddle 1", "Huddle 2", "Huddle 10"]);
    });

    it("draws no tab with nothing under it, and no tab bar for one kind", async () => {
      const q = await mount({ rels: { relationships: [boardroom] } });
      expect(q.queryByRole("tab")).toBeNull();
      expect(things(q)).toHaveLength(1);
      cleanup();
      const codec = await mount({ id: CODEC, rels: { relationships: [rel("dev-42")] } });
      expect(codec.queryByRole("tab")).toBeNull();
    });

    it("names a system with the address of the place it sits at", async () => {
      const room = { id: uuidFor("room-12-01"), name: "hq-tower-12-01", label: "Hq Tower 12 01" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "boardroom-a" ? { ...s, label: "Curie", location_id: room.id, location: room.name } : s));
      const q = await mount({ systems: placed, locations: [room], rels: { relationships: [onSystem("zr-boardroom-a", "boardroom-a", "Curie")] } });
      const line = within(q.getByTestId("relationships")).getByText("Curie").closest("tr")!;
      expect(cell(line, "Location")).toBe("Hq Tower 12 01");
      // In a side panel or on a phone it is under the name, and what comes through
      // under the record.
      expect([...line.querySelectorAll("[data-testid=under]")].map((u) => [u.closest("td")!.cellIndex, u.textContent])).toEqual([[0, "Hq Tower 12 01"], [3, "Values and commands"]]);
    });

    it("tells components that share a label apart by the system each is in, on a row, in the picker and in the search", async () => {
      const bars: Comp[] = ["boardroom-a", "annex"].map((system) => ({
        id: uuidFor(`bar-${system}`), name: `bar-${system}`, label: "Conferencing Bar", system, system_id: uuidFor(system), system_count: 1, actions: ["update", "link"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const more = Array.from({ length: 4 }, (_, i) => rel(`amp-${i}`, { downstream: `amp-${i}`, downstream_id: uuidFor(`amp-${i}`), downstream_label: `Amplifier ${i}` }));
      const q = await mount({ rels: { relationships: [...rels, ...more] }, unmatched: inbox(annex), components: [...components, ...bars] });
      expect(flat(row(q, rels[0]!))).toContain("Boardroom A");
      expect(flat(row(q, rels[1]!))).toContain("Annex");
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      const options = [...within(panel).getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("Conferencing Bar · Annex");
      expect(options).toContain("Conferencing Bar · Boardroom A");
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
      fireEvent.input(search(q), { target: { value: "boardroom" } });
      expect(q.queryByTestId(`relationship-${rels[1]!.id}`)).toBeNull();
      expect(row(q, rels[0]!)).toBeTruthy();
    });

    it("adds the name in the picker where a label and its system both repeat, as two sites' Huddle 1 do", async () => {
      const huddles = ["hq", "regional"].map((site) => ({ ...systems[0]!, id: uuidFor(`${site}-huddle`), name: `${site}-huddle`, label: "Huddle 1" }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update", "link"],
      }));
      const q = await mount({ unmatched: inbox(annex), systems: [...systems, ...huddles], components: [...components, ...bars] });
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      const options = [...within(panel).getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("Conferencing Bar · Huddle 1 (bar-hq-huddle)");
      expect(options).toContain("Conferencing Bar · Huddle 1 (bar-regional-huddle)");
      expect(options).toContain("Huddle 1 (hq-huddle)");
      expect(options).toContain("Huddle 1 (regional-huddle)");
      expect(new Set(options).size).toBe(options.length);
    });

    it("links a component to its page", async () => {
      const panel = rel("amp-ch-1", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [panel] } });
      await openPanel(q, panel);
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${uuidFor("panel-1")}?tab=relationships`);
    });

    it("shows an unmatched record with its count, last heard and the keys it carried, and no empty Unmatched when there are none", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      await showUnmatched(q);
      const unmatched = q.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect(flat(unmatched)).toContain("12 times");
      expect(flat(unmatched)).not.toContain("heard 12");
      expect(flat(unmatched)).toContain("last 40s ago");
      expect(within(unmatched).getByText("participant-count")).toBeTruthy();
      cleanup();
      const wide = await mount({ rels: bound, unmatched: inbox({ ...annex, keys_carried: ["a", "b", "c", "d", "e", "f"] }) });
      await showUnmatched(wide);
      const line = wide.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect(within(line).getByText("d")).toBeTruthy();
      expect(within(line).queryByText("e")).toBeNull();
      expect(within(line).getByText("+2 more")).toBeTruthy();
      cleanup();
      const none = await mount({ rels: bound, unmatched: inbox() });
      expect(none.queryByTestId("unmatched-records")).toBeNull();
      expect(none.container.textContent).not.toContain("Unmatched");
    });

    describe("what the driver's match says", () => {
      const codec9 = { ...annex, key: "ucc-device-id", value: "dev-9",
        says: [{ key: "manufacturer", label: "Manufacturer", value: "Acme" }, { key: "model-number", label: "Model number", value: "Kit 5" }, { key: "serial-number", label: "Serial number", value: "SN1" }],
        match: { outcome: "several", found: 2, differs_from_link: false, matched_on: { field: "Serial number", value: "SN1" }, also_on: [], also_on_count: 0, also_on_hidden: 0, waiting: true, rejected: false,
          candidates: [{ kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" }] } };

      it("says what an unmatched thing is and what it matched on, naming only those the server named", async () => {
        const q = await mount({ rels: bound, unmatched: inbox(codec9) });
        await showUnmatched(q);
        const u = q.getByTestId("unmatched-ucc-device-id-dev-9");
        expect(flat(u)).toContain("Acme Kit 5");
        expect(flat(u)).toContain("Serial number SN1");
        expect(q.getAllByRole("columnheader").map(flat)).toContain("Matched on");
        expect(lines(u)).toEqual(["Serial number SN1", "Codec 1 and more", "Approvals"]);
        expect(within(u).getByRole("link", { name: "Codec 1" }).getAttribute("href")).toBe(`/components/${CODEC}`);
        expect(within(u).getByRole("link", { name: "Approvals" }).getAttribute("href")).toBe(`/approvals?upstream=ucc-platform&kind=ambiguous_match`);
      });

      it("keeps a serial number on one line, so it can be read and compared whole", async () => {
        const q = await mount({ rels: bound, unmatched: inbox({ ...codec9, match: { ...codec9.match, matched_on: { field: "Serial number", value: "SN-4BE6B5B0E6" } } }) });
        await showUnmatched(q);
        const u = q.getByTestId("unmatched-ucc-device-id-dev-9");
        expect(within(u).getByText("SN-4BE6B5B0E6").className).toContain("whitespace-nowrap");
      });

      it("names every candidate in the record's panel, and links the one picked (#3761)", async () => {
        const two = { ...codec9, match: { ...codec9.match, found: 3, candidates: [
          { kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" },
          { kind: "component", id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1" },
        ] } };
        let made: Req | undefined;
        const q = await mount({ rels: bound, unmatched: inbox(two), routes: { [MAKE]: (req: Req) => {
          made = req;
          return rel("dev-9", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
        } } });
        const panel = await openUnmatched(q, "dev-9", "ucc-device-id");
        const found = within(panel).getByTestId("unmatched-candidates");
        expect(within(found).getByRole("link", { name: "Codec 1" }).getAttribute("href")).toBe(`/components/${CODEC}`);
        expect(within(found).getByRole("link", { name: "Panel 1" })).toBeTruthy();
        // Found counts one more than the reader was shown.
        expect(flat(found)).toContain("and more not listed here");
        fireEvent.click(within(found).getByRole("button", { name: "Manage dev-9 as Panel 1" }));
        await waitFor(() => expect(made).toBeTruthy());
        expect(made!.body).toEqual({ type: "manages", upstream: PLATFORM, key: "ucc-device-id", value: "dev-9", downstream_kind: "component", downstream: uuidFor("panel-1") });
      });

      it("offers a candidate only when the reader may link to that candidate's row (#3835, #3889)", async () => {
        const three = { ...codec9, match: { ...codec9.match, found: 3, candidates: [
          { kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" },
          { kind: "component", id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1" },
          { kind: "component", id: uuidFor("elsewhere"), name: "elsewhere", label: "Elsewhere" },
        ] } };
        const comps = components.map((c) => (c.id === uuidFor("panel-1") ? { ...c, actions: ["update"] } : c));
        const q = await mount({ rels: bound, unmatched: inbox(three), components: comps });
        const panel = await openUnmatched(q, "dev-9", "ucc-device-id");
        const found = within(panel).getByTestId("unmatched-candidates");
        expect((within(found).getByRole("button", { name: "Manage dev-9 as Codec 1" }) as HTMLButtonElement).disabled).toBe(false);
        // Update alone on its own row, and a row the page does not know: neither may be chosen.
        expect((within(found).getByRole("button", { name: "Manage dev-9 as Panel 1" }) as HTMLButtonElement).disabled).toBe(true);
        expect((within(found).getByRole("button", { name: "Manage dev-9 as Elsewhere" }) as HTMLButtonElement).disabled).toBe(true);
        // The picker leaves them out too.
        fireEvent.click(within(panel).getByRole("button", { name: "Manage dev-9" }));
        const picker = within(panel).getByLabelText("What dev-9 is about") as HTMLSelectElement;
        expect(Array.from(picker.options).map((o) => o.value)).not.toContain(`component:${uuidFor("panel-1")}`);
        expect(Array.from(picker.options).map((o) => o.value)).toContain(`component:${CODEC}`);
      });

      it.each([
        ["nothing found", { outcome: "none", found: 0 }, ["Serial number SN1", "no match"]],
        ["others of the service have it", { outcome: "shared", found: 1, also_on: ["d1", "d2"], also_on_count: 4, also_on_hidden: 0 }, ["Serial number SN1", "also on d1, d2 and 2 more"]],
        ["another the reader cannot see has it too", { outcome: "shared", found: 1, also_on: ["d3"], also_on_count: 2, also_on_hidden: 1 }, ["Serial number SN1", "also on d3 and 1 you cannot see"]],
        ["only one the reader cannot see has it", { outcome: "shared", found: 1, also_on: [], also_on_count: 1, also_on_hidden: 1 }, ["Serial number SN1", "also on 1 you cannot see"]],
        ["many have it, some of them hidden", { outcome: "shared", found: 1, also_on: ["d1", "d2"], also_on_count: 7, also_on_hidden: 2 }, ["Serial number SN1", "also on d1, d2, 3 more and 2 you cannot see"]],
        ["another has it and is linked", { outcome: "shared", found: 1, also_on: ["d1"], also_on_count: 1, also_on_hidden: 0, waiting: true }, ["Serial number SN1", "also on d1", "Approvals"]],
        ["a person ended the link", { outcome: "unlinked", found: 1 }, ["Serial number SN1", "link ended by a person"]],
        ["a person rejected it", { outcome: "matched", found: 1, rejected: true }, ["Serial number SN1", "rejected"]],
        ["a component with two values", { outcome: "disagrees", found: 1 }, ["Serial number SN1", "two values on Codec 1"]],
        ["a component that manages the service", { outcome: "loop", found: 1 }, ["Serial number SN1", "Codec 1 manages this service"]],
        ["one the reader cannot see", { outcome: "loop", found: 1, candidates: [] }, ["Serial number SN1", "manages this service"]],
        ["the service left it out", { outcome: "no_field", found: 0, matched_on: { field: "Serial number or MAC address", value: "" } }, ["Serial number or MAC address", "not reported"]],
      ])("states the facts of %s, a line each", async (_, over, want) => {
        const q = await mount({ rels: bound, unmatched: inbox({ ...codec9, match: { ...codec9.match, waiting: false, ...over } }) });
        await showUnmatched(q);
        expect(lines(q.getByTestId("unmatched-ucc-device-id-dev-9"))).toEqual(want);
      });

      it("says once that a service with no location matches nothing", async () => {
        const nowhere = (value: string) => ({ ...codec9, value, match: { ...codec9.match, outcome: "no_location", found: 0, candidates: [], waiting: false, matched_on: { field: "", value: "" } } });
        const q = await mount({ rels: bound, unmatched: inbox(nowhere("dev-8"), nowhere("dev-9")) });
        await showUnmatched(q);
        expect(q.getAllByText(/^This service has no location/)).toHaveLength(1);
        expect(within(q.getByTestId("unmatched-ucc-device-id-dev-9")).queryByTestId("matched-on")).toBeNull();
      });

      it("names what a first match found, and links it from its panel too (#3889)", async () => {
        const first = { ...codec9, match: { ...codec9.match, outcome: "matched" as const, found: 1, candidates: [
          { kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" },
        ] } };
        let made: Req | undefined;
        const q = await mount({ rels: bound, unmatched: inbox(first), routes: { [MAKE]: (req: Req) => ((made = req), rel("dev-9")) } });
        await showUnmatched(q);
        expect(lines(q.getByTestId("unmatched-ucc-device-id-dev-9"))).toEqual(["Serial number SN1", "Approvals"]);
        const panel = await openUnmatched(q, "dev-9", "ucc-device-id");
        fireEvent.click(within(within(panel).getByTestId("unmatched-candidates")).getByRole("button", { name: "Manage dev-9 as Codec 1" }));
        await waitFor(() => expect(made).toBeTruthy());
        expect(made!.body).toMatchObject({ value: "dev-9", downstream: CODEC });
      });

      it("does not say the reader cannot see what the match only stopped counting", async () => {
        // The match counts past what it keeps: found is one more than the
        // twenty it names, every one of which the reader may see.
        const many = Array.from({ length: 20 }, (_, i) => ({ kind: "component", id: uuidFor(`codec-${i}`), name: `codec-${i}`, label: `Codec ${i}` }));
        const crowded = { ...codec9, match: { ...codec9.match, found: 21, candidates: many } };
        const q = await mount({ rels: bound, unmatched: inbox(crowded) });
        const panel = await openUnmatched(q, "dev-9", "ucc-device-id");
        const found = within(panel).getByTestId("unmatched-candidates");
        expect(flat(found)).not.toContain("cannot see");
        expect(flat(found)).toContain("and more not listed here");
      });

      it("shows no candidates for a record the match found nothing for", async () => {
        const q = await mount({ rels: bound, unmatched: inbox(annex) });
        const panel = await openUnmatched(q);
        expect(within(panel).queryByTestId("unmatched-candidates")).toBeNull();
      });

      it("finds an unmatched thing by its serial number", async () => {
        const many = Array.from({ length: 13 }, (_, i) => ({ ...annex, value: `zr-${i}` }));
        const q = await mount({ rels: bound, unmatched: inbox(codec9, ...many) });
        await showUnmatched(q);
        fireEvent.input(q.getByLabelText("Search Unmatched"), { target: { value: "sn1" } });
        expect(q.getByTestId("unmatched-ucc-device-id-dev-9")).toBeTruthy();
        expect(q.queryByTestId("unmatched-ucc-room-id-zr-3")).toBeNull();
      });

      const matched = (over: object = {}, r: Partial<Relationship> = {}) =>
        rel("dev-42", { by: "match", last_reported_at: ago(5), ...r, match: { outcome: "matched", found: 1, candidates: [], differs_from_link: false, matched_on: { field: "Serial number", value: "SN1" }, also_on: [], also_on_count: 0, also_on_hidden: 0, waiting: false, rejected: false, ...over } } as Partial<Relationship>);

      it("says a link was made by the driver's match, and by which field", async () => {
        const r = matched();
        const other = rel("dev-43", { downstream: "panel-2", downstream_id: uuidFor("panel-2"), downstream_label: "Panel 2" });
        const q = await mount({ rels: { relationships: [r, other] } });
        expect(flat(row(q, r))).not.toMatch(/match/i);
        fireEvent.keyDown(document.body, { key: "Tab" });
        within(row(q, r)).getByRole("button").focus();
        expect((await screen.findByRole("tooltip")).textContent).toContain("Linked by the driver's match, on serial number");
        within(row(q, other)).getByRole("button").focus();
        await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
      });

      it("says when the match no longer agrees, and links what it finds instead", async () => {
        const r = matched({ differs_from_link: true, waiting: true, candidates: [{ kind: "component", id: uuidFor("panel-1"), name: "panel-1" }] });
        const q = await mount({ rels: { relationships: [r] } });
        const note = within(row(q, r)).getByTestId("match-differs");
        expect(lines(note)).toEqual(["Serial number SN1", "matches panel-1", "Approvals"]);
        expect(within(note).getByRole("link", { name: "panel-1" })).toBeTruthy();
      });

      it("says another record has it too, on a link that does not say which", async () => {
        const r = matched({ outcome: "shared", differs_from_link: true });
        const q = await mount({ rels: { relationships: [r] } });
        expect(lines(within(row(q, r)).getByTestId("match-differs"))).toEqual(["Serial number SN1", "also on another record"]);
      });

      it("says that ending a matched link keeps it from linking there again", async () => {
        const r = matched();
        const q = await mount({ rels: { relationships: [r] } });
        const asked = answerConfirms(false);
        fireEvent.click(within(row(q, r)).getByRole("button", { name: /what it reports/ }));
        await screen.findByTestId("related-panel");
        fireEvent.click(screen.getByRole("button", { name: /^End/ }));
        await waitFor(() => expect(asked).toHaveBeenCalledWith(expect.stringContaining("The driver's match will not link it to codec-1 again")));
      });
    });

    it("shows a managing component whose records are all unmatched", async () => {
      const q = await mount({ unmatched: inbox(annex) });
      expect(q.queryByRole("tab")).toBeNull();
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
    });

    it("manages an unmatched record from its panel, and the row moves into Systems", async () => {
      let made: Req | undefined;
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: {
          [MAKE]: (req: Req) => {
            made = req;
            return annexRel;
          },
          [COMPONENT_RELS]: () => ({ component: "x", relationships: made ? [...bound.relationships, annexRel] : bound.relationships }),
          [UNMATCHED]: () => (made ? inbox() : inbox(annex)),
        },
      });
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      const picker = within(panel).getByLabelText("What zr-annex-1 is about") as HTMLSelectElement;
      // What the caller may link to, never the managing component itself.
      const values = Array.from(picker.options).map((o) => o.value);
      expect(values).toContain(`system:${uuidFor("annex")}`);
      expect(values).toContain(`component:${uuidFor("panel-1")}`);
      expect(values).not.toContain(`component:${PLATFORM}`);
      fireEvent.change(picker, { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1 as the one picked" }));
      await waitFor(() => expect(made).toBeTruthy());
      expect(made!.body).toEqual({ type: "manages", upstream: PLATFORM, key: "ucc-room-id", value: "zr-annex-1", downstream_kind: "system", downstream: uuidFor("annex") });
      await waitFor(() => expect(flat(row(q, annexRel))).toContain("Annex"));
      expect(how(row(q, annexRel))).toBe("manages");
      expect(q.queryByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeNull();
    });

    it("schedules a booking service's unmatched calendar to a system, never a component", async () => {
      let made: Req | undefined;
      const calendar = { ...annex, relationship_type: "schedules", key: "room-calendar-id", value: "cal-annex" };
      const q = await mount({
        id: BOOKING,
        unmatched: inbox(calendar),
        routes: { [MAKE]: (req: Req) => ((made = req), booked("cal-annex", "annex", "Annex")) },
      });
      const panel = await openUnmatched(q, "cal-annex", "room-calendar-id");
      fireEvent.click(within(panel).getByRole("button", { name: "Schedule cal-annex" }));
      const picker = within(panel).getByLabelText("What cal-annex is about") as HTMLSelectElement;
      expect(picker.options[0]!.textContent).toBe("Pick a system…");
      expect(Array.from(picker.options).some((o) => o.value.startsWith("component:"))).toBe(false);
      fireEvent.change(picker, { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Schedule cal-annex as the one picked" }));
      await waitFor(() => expect(made).toBeTruthy());
      expect(made!.body).toMatchObject({ type: "schedules", upstream: BOOKING, key: "room-calendar-id", value: "cal-annex" });
    });

    it("shows a refusal in plain words and keeps the row where it was", async () => {
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: { [MAKE]: () => reply({ status: 403, title: "Forbidden", detail: "Ask for system:update over the system." }, 403) },
      });
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      fireEvent.change(within(panel).getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1 as the one picked" }));
      expect((await within(panel).findByRole("alert")).textContent).toContain("Not allowed: Ask for system:update over the system.");
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
    });

    it("reads the lists again when the one picked is gone", async () => {
      let refused = false;
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: {
          [MAKE]: () => {
            refused = true;
            return reply({ status: 404, title: "Not Found", detail: "system not found" }, 404);
          },
          "/systems": () => ({ systems: refused ? systems.slice(0, 1) : systems }),
        },
      });
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      fireEvent.change(within(panel).getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1 as the one picked" }));
      expect((await within(panel).findByRole("alert")).textContent).toContain("Not found: it is gone, or outside what you can see.");
      await waitFor(() => expect(q.server.callsTo("GET", "/systems").length).toBe(2));
    });

    it("ends one after a confirm, and the record reads as unmatched again", async () => {
      const asked = answerConfirms(true);
      let del: string | undefined;
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: {
          [END]: (req: Req) => {
            del = req.path;
            return reply(null, 204);
          },
          [COMPONENT_RELS]: () => ({ component: "x", relationships: del ? [bound.relationships[1]] : bound.relationships }),
          [UNMATCHED]: () => (del ? inbox(annex, { ...annex, value: "zr-boardroom-a", count: 1 }) : inbox(annex)),
        },
      });
      await openPanel(q, boardroom);
      fireEvent.click(screen.getByRole("button", { name: "End: Manages Boardroom A" }));
      expect(asked).toHaveBeenCalled();
      expect(asked.mock.calls[0]![0]).toContain("from Unmatched on ucc-platform's page");
      await waitFor(() => expect(del).toBe(`/relationships/${boardroom.id}`));
      await waitFor(() => expect(q.getByTestId("unmatched-ucc-room-id-zr-boardroom-a")).toBeTruthy());
      expect(q.queryByTestId(`relationship-${boardroom.id}`)).toBeNull();
    });

    it("does nothing when the end is not confirmed", async () => {
      answerConfirms(false);
      const q = await mount({ rels: bound });
      await openPanel(q, boardroom);
      await q.server.settle();
      const reads = q.server.calls.length;
      fireEvent.click(screen.getByRole("button", { name: "End: Manages Boardroom A" }));
      await q.server.settle();
      expect(q.server.calls.length).toBe(reads);
    });

    it("says one already gone in its own words, and reads the lists again", async () => {
      answerConfirms(true);
      const q = await mount({
        rels: bound,
        routes: { [END]: () => reply({ status: 404, title: "Not Found", detail: "relationship not found" }, 404) },
      });
      await openPanel(q, boardroom);
      fireEvent.click(screen.getByRole("button", { name: "End: Manages Boardroom A" }));
      expect((await screen.findByRole("alert")).textContent).toContain("This relationship is already gone, or outside what you can see.");
      await waitFor(() => expect(q.server.callsTo("GET", `/components/${PLATFORM}/relationships`).length).toBe(2));
    });

    it("offers End to someone who may update either end, and to nobody else (#3889)", async () => {
      const mine = onSystem("zr-boardroom-a", "boardroom-a");
      const rels = { relationships: [mine] };
      const read = [{ ...systems[0]!, actions: ["read"] }, systems[1]!];
      for (const [canUpdate, list, offered] of [[true, read, true], [false, systems, true], [false, read, false]] as const) {
        const q = await mount({ rels, canUpdate, systems: [...list] });
        await openPanel(q, mine);
        expect(!!screen.queryByRole("button", { name: /^End/ })).toBe(offered);
        cleanup();
        window.history.pushState({}, "", "/");
      }
    });

    describe("with many records", () => {
      const many = Array.from({ length: 60 }, (_, i) => onSystem(`zr-room-${String(i + 1).padStart(3, "0")}`, `room-${i + 1}`, `Room ${i + 1}`));
      const lost = Array.from({ length: 40 }, (_, i) => ({ ...annex, value: `zr-lost-${String(i + 1).padStart(3, "0")}` }));
      const manySystems: System[] = many.map((r) => ({ id: r.downstream_id, name: r.downstream, label: r.downstream_label, member_count: 1, actions: ["update"] }));

      it("shows the first 25 of each list, then more on request", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        expect(things(q)).toHaveLength(25);
        expect(q.getByText("Unmatched (40)")).toBeTruthy();
        fireEvent.click(q.getByRole("button", { name: "Show 25 more of 35" }));
        expect(things(q)).toHaveLength(50);
        fireEvent.click(q.getByRole("button", { name: "Show 10 more" }));
        expect(things(q)).toHaveLength(60);
        expect(q.queryByRole("button", { name: "Show 10 more" })).toBeNull();
        expect(within(q.getByTestId("unmatched-records")).getAllByText(/^zr-lost-/).length).toBe(25);
        fireEvent.click(q.getByRole("button", { name: "Show 15 more" }));
        expect(within(q.getByTestId("unmatched-records")).getAllByText(/^zr-lost-/).length).toBe(40);
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
      });

      it("keeps the components one tab away from many systems", async () => {
        const codecs = Array.from({ length: 12 }, (_, i) => rel(`dev-${i + 10}`, { downstream: `codec-${i + 10}`, downstream_id: uuidFor(`codec-${i + 10}`), downstream_label: `Codec ${i + 10}` }));
        const q = await mount({ rels: { relationships: [...many, ...codecs] }, systems: manySystems });
        expect(things(q)).toHaveLength(25);
        fireEvent.click(q.getByRole("tab", { name: "Components (12)" }));
        await waitFor(() => expect(things(q)).toHaveLength(12));
        // The search narrows the table; the tab still counts every row.
        fireEvent.input(search(q), { target: { value: "codec 1" } });
        expect(things(q)).toHaveLength(10);
        expect(q.getByRole("tab", { name: "Components (12)" })).toBeTruthy();
      });

      it("searches the record or the name, and says when nothing matches", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        fireEvent.input(search(q), { target: { value: "zr-room-060" } });
        expect(things(q)).toHaveLength(1);
        fireEvent.input(search(q), { target: { value: "room 7" } });
        expect(things(q).map(flat)[0]).toMatch(/^Room 7/);
        fireEvent.input(search(q), { target: { value: "no such thing" } });
        expect(q.container.textContent).toContain("Nothing matches.");
      });

      it("has a search box from six rows on, in each card, and none on a shorter one", async () => {
        const short = await mount({ rels: { relationships: many.slice(0, 5) }, unmatched: inbox(...lost.slice(0, 5)), systems: manySystems });
        expect(short.queryByRole("searchbox")).toBeNull();
        cleanup();
        const long = await mount({ rels: { relationships: many.slice(0, 6) }, unmatched: inbox(...lost.slice(0, 6)), systems: manySystems });
        expect(search(long)).toBeTruthy();
        expect(search(long, "Unmatched")).toBeTruthy();
      });

      it("shows every row once a list is too short for the search that was typed", async () => {
        let list = many.slice(0, 6);
        const q = await mount({ systems: manySystems, routes: { [COMPONENT_RELS]: () => ({ component: "x", relationships: list }) } });
        fireEvent.input(search(q), { target: { value: "room 1" } });
        expect(things(q)).toHaveLength(1);
        list = many.slice(0, 5);
        await revalidated([subjectRelationshipsQuery.keyFor("component", PLATFORM)]);
        await waitFor(() => expect(things(q)).toHaveLength(5));
        expect(q.queryByRole("searchbox")).toBeNull();
      });
    });
  });

  describe("the side panel", () => {
    const managed = rel("dev-42", { last_reported_at: ago(120) });
    const REPORTED = (read: string, id: string) => `/components/${id}/reported/${read}`;
    const reportedBody = {
      "/components/{name}/reported/values": {
        component: "x",
        values: [{ kind: "metric", key: "participant-count", label: "Participants", value: 7, unit: "people", ts: ago(30), observed_at: ago(30), owner_kind: "component", owner: "codec-1", owner_id: CODEC }],
        total: 1,
      },
      "/components/{name}/reported/events": { component: "x", events: [{ key: "call-started", message: "Weekly sync", ts: ago(60), owner_kind: "component", owner: "codec-1", owner_id: CODEC }], more: false },
      "/components/{name}/reported/logs": { component: "x", logs: [{ message: "codec rebooted", ts: ago(50), owner_kind: "component", owner: "codec-1", owner_id: CODEC }], more: false },
    };

    it("opens from anywhere on the row, and puts itself in the address so Back closes it", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
      const tr = row(q, managed);
      expect(within(tr).getByRole("button", { name: /: what it reports$/ }).tagName).toBe("BUTTON");
      fireEvent.click(tr);
      expect(await screen.findByTestId("related-panel")).toBeTruthy();
      expect(window.location.search).toContain(`related=${encodeURIComponent(`downstream:component:${PLATFORM}`)}`);
    });

    it("reads what the managing component reported on this one thing, from the thing's page", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] }, routes: reportedBody });
      const panel = await openPanel(q, managed);
      await q.server.settle();
      for (const read of ["values", "events", "logs"]) {
        const calls = q.server.callsTo("GET", REPORTED(read, PLATFORM));
        expect(calls.length).toBeGreaterThan(0);
        expect(calls[0]!.query).toContain("owner_kind=component");
        expect(calls[0]!.query).toContain(`owner=${CODEC}`);
      }
      expect(within(panel).getByText("Participants")).toBeTruthy();
      expect(within(panel).getByText("call-started: Weekly sync")).toBeTruthy();
      expect(within(panel).getByText("codec rebooted")).toBeTruthy();
      // The panel is about one thing, so no row names where it landed.
      expect(within(panel).queryByText("Landed on")).toBeNull();
      expect(within(panel).queryByRole("columnheader", { name: "Landed on" })).toBeNull();
    });

    it("reads the same from the managing component's page, that component being this page", async () => {
      const q = await mount({ rels: { relationships: [managed] }, routes: reportedBody });
      const panel = await openPanel(q, managed);
      await q.server.settle();
      const calls = q.server.callsTo("GET", REPORTED("values", PLATFORM));
      expect(calls[0]!.query).toContain(`owner=${CODEC}`);
      expect(within(panel).getByTestId("related-line").textContent).toBe("Managed by UCC Platform");
    });

    it("titles the panel the same from both ends, the thing with its address", async () => {
      const inSystem = components.map((c) => (c.id === CODEC ? { ...c, system_id: uuidFor("boardroom-a") } : c));
      const fromThing = await mount({ id: CODEC, rels: { relationships: [managed] }, components: inSystem });
      await openPanel(fromThing, managed);
      const a = flat(screen.getByRole("dialog"));
      expect(a).toContain("codec-1");
      expect(a).toContain("Boardroom A");
      fromThing.unmount();
      cleanup();
      window.history.replaceState(null, "", "/");
      const fromManager = await mount({ rels: { relationships: [managed] }, components: inSystem });
      await openPanel(fromManager, managed);
      const b = flat(screen.getByRole("dialog"));
      expect(b).toContain("Boardroom A");
      expect(b.indexOf("Codec 1")).toBe(a.indexOf("Codec 1"));
    });

    it("draws values reported per row as one line per key with its rows folded, and says Last observed", async () => {
      const peripherals = ["dev-1", "dev-2", "dev-3", "dev-4", "dev-5"].map((instance) => ({
        kind: "property", key: "peripheral-kind", label: "Peripheral Kind", instance, value: "camera", ts: ago(30), observed_at: ago(7), owner_kind: "component", owner: "codec-1", owner_id: CODEC,
      }));
      const routes = { ...reportedBody, "/components/{name}/reported/values": { component: "x", values: [...peripherals, ...reportedBody["/components/{name}/reported/values"].values], total: 6 } };
      const q = await mount({ id: CODEC, rels: { relationships: [managed] }, routes });
      const panel = await openPanel(q, managed);
      await q.server.settle();
      const keyRows = within(panel).getAllByTestId(/^key-row-/);
      expect(keyRows).toHaveLength(2);
      const folded = within(panel).getByTestId("key-row-peripheral-kind");
      expect(flat(folded)).toContain("Peripheral Kind");
      expect(within(folded).getByTestId("instance-tag").textContent).toBe("5 instances");
      expect(panel.textContent).not.toContain("(dev-1)");
      expect(within(panel).getByRole("columnheader", { name: "Last observed" })).toBeTruthy();
      expect(within(panel).queryByRole("columnheader", { name: "Last reported" })).toBeNull();
      expect(flat(folded)).toContain("7s ago");
    });

    it("says nothing reported yet in one plain line, and takes no space for a part with nothing", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
      const panel = await openPanel(q, managed);
      expect((await within(panel).findByTestId("related-nothing")).textContent).toBe("Nothing reported yet.");
      expect(within(panel).queryByText("Values")).toBeNull();
      expect(within(panel).queryByText("Events and logs")).toBeNull();
    });

    describe("a read that failed", () => {
      const boom = () => reply({ status: 500, title: "Internal Server Error", detail: "the read broke" }, 500);
      const VALUES = "/components/{name}/reported/values";
      const EVENTS = "/components/{name}/reported/events";
      const LOGS = "/components/{name}/reported/logs";

      it("shows the console's alert with the error, not 'nothing reported yet', when one read fails", async () => {
        const q = await mount({ id: CODEC, rels: { relationships: [managed] }, routes: { [VALUES]: boom } });
        const panel = await openPanel(q, managed);
        const alert = await within(panel).findByRole("alert");
        expect(alert.textContent).toContain("the read broke");
        expect(within(alert).getByRole("button", { name: "Retry" })).toBeTruthy();
        expect(within(panel).queryByTestId("related-nothing")).toBeNull();
        expect(within(panel).queryByText("You may not view what this component reports.")).toBeNull();
      });

      it("does not call a server error on every read a permission refusal, and Retry reads again and recovers", async () => {
        let fail = true;
        const read = (ok: unknown) => () => (fail ? boom() : ok);
        const q = await mount({
          id: CODEC,
          rels: { relationships: [managed] },
          routes: {
            [VALUES]: read(reportedBody[VALUES]),
            [EVENTS]: read(reportedBody[EVENTS]),
            [LOGS]: read(reportedBody[LOGS]),
          },
        });
        const panel = await openPanel(q, managed);
        const alert = await within(panel).findByRole("alert");
        expect(within(panel).queryByText("You may not view what this component reports.")).toBeNull();
        fail = false;
        fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
        expect(await within(panel).findByText("Participants")).toBeTruthy();
        expect(within(panel).queryByRole("alert")).toBeNull();
      });

      it("says the permission sentence for a 403 on every read", async () => {
        const refuse = () => reply({ status: 403, title: "Forbidden", detail: "no" }, 403);
        const q = await mount({ id: CODEC, rels: { relationships: [managed] }, routes: { [VALUES]: refuse, [EVENTS]: refuse, [LOGS]: refuse } });
        const panel = await openPanel(q, managed);
        expect(await within(panel).findByText("You may not view what this component reports.")).toBeTruthy();
        expect(within(panel).queryByRole("alert")).toBeNull();
      });
    });

    describe("the address", () => {
      const relatedKey = (r: Relationship) => `downstream:component:${r.upstream_id}`;
      const stale = (key: string) => window.history.replaceState(null, "", `/?related=${encodeURIComponent(key)}`);

      it("drops a ?related= that names nothing, by replacing, once the relationships have been read", async () => {
        stale(`downstream:component:${uuidFor("gone")}`);
        const before = window.history.length;
        const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        expect(screen.queryByTestId("related-panel")).toBeNull();
        expect(window.history.length).toBe(before);
        expect(q.getByTestId("relationships")).toBeTruthy();
      });

      it("keeps a ?related= that names a row, and opens its panel", async () => {
        stale(relatedKey(managed));
        await mount({ id: CODEC, rels: { relationships: [managed] } });
        expect(await screen.findByTestId("related-panel")).toBeTruthy();
        expect(window.location.search).toContain("related=");
      });

      it("keeps the address when the relationships could not be read, since it cannot tell", async () => {
        stale(`downstream:component:${uuidFor("gone")}`);
        const q = await mount({ id: CODEC, routes: { [COMPONENT_RELS]: () => reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) } });
        await q.findByRole("alert");
        expect(window.location.search).toContain("related=");
      });

      it("drops the address when the only relationship is ended from inside its panel", async () => {
        answerConfirms(true);
        let gone = false;
        const q = await mount({
          id: CODEC,
          rels: { relationships: [managed] },
          routes: {
            [END]: () => {
              gone = true;
              return reply(null, 204);
            },
            [COMPONENT_RELS]: () => ({ component: "x", relationships: gone ? [] : [managed] }),
          },
        });
        await openPanel(q, managed);
        expect(window.location.search).toContain("related=");
        fireEvent.click(screen.getByRole("button", { name: "End: Managed by UCC Platform" }));
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
      });

      it("closes as its own step, so Back opens the panel again, and gives the focus back to its row", async () => {
        const q = await mount({ id: CODEC, rels: { relationships: [managed] } });
        const start = window.history.length;
        await openPanel(q, managed);
        expect(window.history.length).toBe(start + 1);
        fireEvent.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        expect(window.history.length).toBe(start + 2);
        await waitFor(() => expect(document.activeElement).toBe(within(row(q, managed)).getByRole("button", { name: /: what it reports$/ })));
      });
    });

    it("says a reader may not view what the component reports, when every read refuses", async () => {
      const refuse = () => reply({ status: 404, title: "Not Found", detail: "component not found" }, 404);
      const q = await mount({
        id: CODEC,
        rels: { relationships: [managed] },
        routes: { "/components/{name}/reported/values": refuse, "/components/{name}/reported/events": refuse, "/components/{name}/reported/logs": refuse },
      });
      const panel = await openPanel(q, managed);
      expect(await within(panel).findByText("You may not view what this component reports.")).toBeTruthy();
      expect(within(panel).queryByTestId("related-nothing")).toBeNull();
    });

    it("holds a thing known by two records as one row, with each record and each End in the panel", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id", last_reported_at: ago(90) });
      const q = await mount({ id: CODEC, rels: { relationships: [managed, byRoom] } });
      expect(things(q)).toHaveLength(1);
      expect(how(row(q, managed))).toBe("managed by");
      const panel = await openPanel(q, managed);
      expect(within(panel).getByTestId(`related-rel-${managed.id}`).textContent).toContain("dev-42");
      expect(within(panel).getByTestId(`related-rel-${byRoom.id}`).textContent).toContain("zr-9");
      expect(within(screen.getByRole("dialog").querySelector("footer") as HTMLElement).getAllByRole("button", { name: /^End/ })).toHaveLength(2);
    });

    it("tells two things with one label and no place apart by name, never by a record", async () => {
      const label = { downstream_label: "Codec 1", last_reported_at: ago(60) };
      const first = rel("dev-42", label);
      const byRoom = rel("zr-9", { key: "ucc-room-id", ...label });
      const other = rel("dev-77", { downstream: "codec-2", downstream_id: uuidFor("codec-2"), ...label });
      const q = await mount({
        rels: { relationships: [first, byRoom, other] },
        components: [...components, { id: uuidFor("codec-2"), name: "codec-2", label: "Codec 1", system_count: 1, actions: ["update", "link"] }],
      });
      const lines = things(q);
      expect(lines).toHaveLength(2);
      // The location column tells them apart; the name column stays the name.
      expect(cell(lines[0]!, "Location")).toContain("codec-1");
      expect(cell(lines[1]!, "Location")).toContain("codec-2");
      for (const l of lines) expect(cells(l)[0]).toBe("Codec 1");
    });

    it("keeps the search finding any record of a thing, and counts things", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id" });
      const many = Array.from({ length: 12 }, (_, i) => rel(`other-${i}`, { downstream: `bar-${i}`, downstream_id: uuidFor(`bar-${i}`), downstream_label: `Bar ${i}` }));
      const q = await mount({ rels: { relationships: [managed, byRoom, ...many] } });
      // Two relationships with one codec, and twelve with bars: thirteen things.
      expect(things(q)).toHaveLength(13);
      fireEvent.input(search(q), { target: { value: "zr-9" } });
      expect(things(q).map(flat)).toEqual([expect.stringMatching(/^codec-1/)]);
      expect(how(things(q)[0]!)).toBe("manages");
    });

    it("opens an unmatched row with its record, count, first and last heard and the value names, and manages from it", async () => {
      let made: Req | undefined;
      const q = await mount({
        rels: { relationships: [managed] },
        unmatched: inbox(annex),
        routes: {
          [MAKE]: (req: Req) => {
            made = req;
            return rel("zr-annex-1", { key: "ucc-room-id", downstream_kind: "system", downstream: "annex", downstream_id: uuidFor("annex") });
          },
        },
      });
      const panel = await openUnmatched(q);
      expect(flat(panel)).toContain("zr-annex-1");
      expect(flat(panel)).toContain("Heard12 times");
      expect(flat(panel)).toContain("First heard10m ago");
      expect(flat(panel)).toContain("Last heard40s ago");
      expect(within(panel).getByText("participant-count")).toBeTruthy();
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      fireEvent.change(within(panel).getByRole("combobox"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1 as the one picked" }));
      await waitFor(() => expect(made).toBeTruthy());
      expect(made!.body).toMatchObject({ key: "ucc-room-id", value: "zr-annex-1", downstream_kind: "system", downstream: uuidFor("annex") });
    });
  });

  describe("what an unmatched thing last said", () => {
    const withValues = {
      ...annex,
      keys_carried: ["meeting-active", "participant-count", "room-opened"],
      values: [
        { key: "participant-count", label: "Participant count", kind: "metric", value: "7", unit: "people", last_observed_at: ago(40) },
        { key: "meeting-active", label: "Meeting active", kind: "property", value: "true", last_observed_at: ago(3000) },
      ],
    };

    it("shows each value with its latest value and when it was last observed, in the Values table", async () => {
      const q = await mount({ rels: { relationships: [rel("dev-42")] }, unmatched: inbox(withValues) });
      await showUnmatched(q);
      fireEvent.click(q.getByTestId("unmatched-ucc-room-id-zr-annex-1"));
      const panel = await screen.findByTestId("related-panel");
      const table = within(panel).getByRole("table", { name: "Values it carried" });
      expect(["Name", "Value", "Last observed"].every((h) => within(table).getByRole("columnheader", { name: h }))).toBe(true);
      const rows = [...table.querySelectorAll("tbody tr")].map(flat);
      expect(rows).toHaveLength(2);
      expect(rows[0]).toContain("Participant count");
      expect(rows[0]).toContain("7");
      expect(rows[0]).toContain("people");
      expect(rows[0]).toContain("40s ago");
      expect(rows[1]).toContain("Meeting active");
      expect(rows[1]).toContain("true");
      expect(rows[1]).toContain("50m ago");
      // A name that is not a value (an event) is still said.
      expect(flat(panel)).toContain("room-opened");
      expect(flat(panel)).not.toMatch(/record/i);
    });

    it("keeps the names as badges when the service sent no value", async () => {
      const q = await mount({ rels: { relationships: [rel("dev-42")] }, unmatched: inbox({ ...annex, values: [] }) });
      await showUnmatched(q);
      fireEvent.click(q.getByTestId("unmatched-ucc-room-id-zr-annex-1"));
      const panel = await screen.findByTestId("related-panel");
      expect(within(panel).queryByRole("table")).toBeNull();
      expect(within(panel).getByText("participant-count")).toBeTruthy();
    });

    it("names the other record of two that have one serial number", async () => {
      const twin = (value: string, other: string) => ({
        ...annex, key: "ucc-device-id", value, values: [],
        says: [{ key: "serial-number", label: "Serial number", value: "SN2" }],
        match: { outcome: "shared", found: 1, differs_from_link: false, matched_on: { field: "Serial number", value: "SN2" },
          also_on: [other], also_on_count: 1, also_on_hidden: 0, waiting: false, rejected: false, candidates: [] },
      });
      const q = await mount({ rels: { relationships: [rel("dev-42")] }, unmatched: inbox(twin("dev-7", "dev-8"), twin("dev-8", "dev-7")) });
      await showUnmatched(q);
      expect(lines(q.getByTestId("unmatched-ucc-device-id-dev-7"))).toEqual(["Serial number SN2", "also on dev-8"]);
      expect(lines(q.getByTestId("unmatched-ucc-device-id-dev-8"))).toEqual(["Serial number SN2", "also on dev-7"]);
    });
  });

  describe("read only", () => {
    it("shows every row and offers no way to make or end one to a caller who can update neither end", async () => {
      const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
      const panel = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1") });
      const q = await mount({ canUpdate: false, rels: { relationships: [boardroom, panel] }, unmatched: inbox(annex), components: readOnly, systems: systems.map((s) => ({ ...s, actions: ["read"] })) });
      expect(flat(row(q, boardroom))).toContain("Boardroom A");
      expect(q.queryByTestId("unmatched-card")).toBeNull();
      await openPanel(q, boardroom);
      expect(screen.queryByRole("button", { name: /^(End|Manage|Schedule)\b/ })).toBeNull();
    });
  });

  describe("states", () => {
    it("draws nothing while it loads, and no empty box", async () => {
      const q = await mount({ settle: false, rels: { relationships: [rel("dev-42")] } });
      expect(q.container.textContent).toBe("");
      await q.server.settle();
      expect(q.getByTestId("relationships")).toBeTruthy();
    });

    it("is only a way to add one on a quiet component, and nothing for a reader, and reads no list for it", async () => {
      const q = await mount({ rels: { relationships: [] }, unmatched: inbox() });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("Add relationship");
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations"].includes(c.path))).toEqual([]);
      cleanup();
      const viewer = await mount({ canUpdate: false });
      expect(viewer.container.textContent).toBe("");
    });

    // Every component is a member of some system, and a system has its
    // members: those rows are no card's, so they draw nothing and read no list.
    it("renders nothing and reads no list when its only rows are memberships", async () => {
      const member = rel("", { type: "membership", upstream: "codec-1", upstream_id: CODEC, upstream_label: "Codec 1", upstream_verb: "member of", downstream_verb: "has member", downstream_kind: "system", downstream: "boardroom-a", downstream_id: uuidFor("boardroom-a"), key: undefined, value: undefined, upstream_instance: undefined, comes_through: [] });
      const q = await mount({ id: CODEC, rels: { relationships: [member] } });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("Add relationship");
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations"].includes(c.path))).toEqual([]);
    });

    it("renders nothing on a quiet system", async () => {
      const q = await mount({ kind: "system", systemRels: { relationships: [] } });
      expect(q.container.textContent).toBe("");
    });

    it("says it could not read, and Retry reads again and recovers", async () => {
      let fail = true;
      const q = await mount({
        id: CODEC,
        routes: {
          [COMPONENT_RELS]: () => (fail ? reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) : { component: "x", relationships: [rel("dev-42")] }),
        },
      });
      const alert = await q.findByRole("alert");
      expect(alert.textContent).toContain("Could not read its relationships");
      fail = false;
      fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
      await waitFor(() => expect(things(q).map(how)).toEqual(["managed by"]));
      expect(q.queryByRole("alert")).toBeNull();
    });
  });
});

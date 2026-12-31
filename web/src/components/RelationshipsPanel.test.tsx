import { describe, it, expect, vi, afterEach } from "vitest";
import { tipOf } from "../test-tip";
import { cleanup, render, fireEvent, screen, waitFor, within } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Chip } from "../lib/predicate";
import { createRelationshipFilter } from "../lib/relationship_filter";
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
import { type Approval } from "../lib/approvals";
import { ago as agoMs, freezeClock } from "../testing/clock";

// A component's or a system's Relationships tab (#3633, #3739, #4036): one tree for
// every way of being joined and every state, the same on both pages, one row per thing
// per way, End, Manage, Approve and Remove in the side panel a row opens, and only the
// way to add one on a quiet page. A fake API server answers the reads and the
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
const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const COMPONENT_RELS = "/components/{name}/relationships";
const SYSTEM_RELS = "/systems/{name}/relationships";
const UNMATCHED = "/components/{name}/unmatched";
const MAKE = "POST /relationships";
const END = "DELETE /relationships/{id}";

const HEALTHS = "/components:health";
const asked = (query: string | URLSearchParams) => new URLSearchParams(query).getAll("component");
async function mount(opts: {
  kind?: "component" | "system";
  id?: string;
  rels?: Body;
  systemRels?: Body;
  unmatched?: UnmatchedRecords;
  canUpdate?: boolean;
  canDecide?: boolean;
  approvals?: Approval[];
  // The health of components in no system the fleet view draws, and the systems it does.
  health?: Record<string, string>;
  fleet?: unknown[];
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
    "/components/{name}/dependencies": { component: "x", upstreams: [], dependents: [] },
    "/components/{name}/reachability": { component: "x", endpoints: [] },
    // The fleet view names the same locations, and the same systems at them.
    "/views/fleet": {
      locations: (opts.locations ?? []).map((l) => ({ id: l.id, name: l.name, label: l.label, parent: l.parent_id })),
      systems: opts.fleet ?? (opts.systems ?? []).map((s) => ({ id: s.id, name: s.name, label: s.label, location: s.location_id, dots: [] })),
    },
    // The health of the ones asked for that the reader may read.
    [HEALTHS]: (req: Req) => ({ components: asked(req.query).filter((id) => opts.health?.[id]).map((component) => ({ component, health: opts.health![component] })) }),
    "/approvals": { approvals: opts.approvals ?? [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    // The side panel's reads: nothing reported unless a test says otherwise.
    "/components/{name}/reported/values": { component: "x", values: [], total: 0 },
    "/components/{name}/reported/events": { component: "x", events: [], more: false },
    "/components/{name}/reported/logs": { component: "x", logs: [], more: false },
    ...opts.routes,
  });
  const id = opts.id ?? (kind === "system" ? uuidFor("boardroom-a") : PLATFORM);
  const Tab = () => {
    const filter = createRelationshipFilter("page", () => {});
    return <RelationshipsPanel kind={kind} id={id} canUpdate={opts.canUpdate ?? true} canDecide={opts.canDecide ?? true} host="page" filter={filter} />;
  };
  const result = render(() => <Tab />);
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
// A row's cell under a column's heading, and how the row is joined to this page. Where
// every row is joined the same way there is no such column, and the first heading says it.
const heads = (q: { getAllByRole: Mounted["getAllByRole"] }) => q.getAllByRole("columnheader").map(flat);
const cells = (el: Element) => [...el.querySelectorAll("[role=gridcell]")].map(flat);
const headsOf = (el: Element) => [...el.closest("[role=treegrid]")!.querySelectorAll("[role=columnheader]")].map(flat);
const cell = (el: Element, col: string) => cells(el)[headsOf(el).indexOf(col)];
// The words of the connection, which its icon says to a screen reader and on its tip.
const said = (el: Element) => el.querySelector("[role=gridcell] [data-way]")?.getAttribute("aria-label");
const how = (el: Element) => said(el) ?? headsOf(el)[0]!.toLowerCase();
// The small text under a name that says where the thing is, when the page is elsewhere.
const under = (el: Element) => el.querySelector("[data-testid=row-location]")?.textContent ?? "";
const things = (q: { getByTestId: (id: string) => HTMLElement }) => [...q.getByTestId("relationships").querySelectorAll("[role=row][data-key]")];
const names = (q: Mounted) => things(q).map((r) => cells(r)[0]!);
// Enough other rows to search among.
const others = Array.from({ length: 6 }, (_, i) => onSystem(`other-${i}`, `other-${i}`, `Other ${i}`));
const bar = (q: Mounted) => q.getByRole("combobox");
const type = (q: Mounted, text: string) => fireEvent.input(bar(q), { target: { value: text } });
const chip = (q: Mounted, text: string) => { type(q, text); fireEvent.keyDown(bar(q), { key: "Enter" }); };
// A row opens its side panel. The panel is portaled, so it is read from screen.
const openPanel = async (q: Mounted, r: Relationship) => {
  fireEvent.click(row(q, r));
  return await screen.findByTestId("related-panel");
};
// An unmatched record opens its own panel, which holds Manage.
const openUnmatched = async (q: Mounted, value = "zr-annex-1", key = "ucc-room-id") => {
  fireEvent.click(await q.findByTestId(`unmatched-${key}-${value}`));
  return await screen.findByTestId("related-panel");
};
// The lines of a Matched on cell.
const lines = (el: Element) => [...within(el as HTMLElement).getByTestId("matched-on").children].map(flat);
// What is pending for one of the platform's records: a link to one component, or a choice.
const approvalOf = (record: string, to: string[], over: Partial<Approval> = {}): Approval =>
  ({
    id: `item-${record}`, kind: to.length > 1 ? "ambiguous_match" : "first_match", subject: { kind: "record", name: record, key: "ucc-device-id", label: "Acme Kit 5" },
    upstream: { kind: "component", id: PLATFORM, name: "ucc-platform", label: "UCC Platform" }, matched_on: { field: "Serial number", value: "SN1", components: [] },
    choices: to.map((name) => ({ kind: "component", id: uuidFor(name), name, label: components.find((c) => c.name === name)?.label })), found: to.length, more: false, current_hidden: false,
    can_approve: true, permissions: [], missing: [], locations: [], proposed_at: ago(120), ...over,
  }) as Approval;
const fold = (q: Mounted, name: string) => fireEvent.click(q.getByRole("button", { name: `Expand ${name}` }));

describe("RelationshipsPanel", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  // The tree (#4036): one row for each thing in one status, systems on top with what of
  // each is linked here folded under them, what needs a person first.
  describe("the tree", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const codec = rel("dev-42", { downstream_label: "Codec 1" });

    it("is one list, one row for each thing, and says once how they are all joined", async () => {
      const q = await mount({ rels: { relationships: [codec, boardroom] } });
      expect(names(q)).toEqual([expect.stringMatching(/^Boardroom A/), expect.stringMatching(/^Codec 1/)]);
      // Every row is managed, so the first heading says it and no column repeats it.
      expect(heads(q)).toEqual(["Manages", "Record", "Status"]);
      cleanup();
      const mixed = await mount({ rels: { relationships: [codec, booked("cal-1", "annex", "Annex", { upstream_id: PLATFORM })] } });
      expect(heads(mixed)).toEqual(["Name", "Connection", "Record", "Status"]);
      expect(things(mixed).map(how)).toEqual(["Schedules Annex", "Manages Codec 1"]);
    });

    it("says it from this page's side, as the API words it", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [codec] } });
      expect(how(row(q, codec))).toBe("Managed by UCC Platform");
    });

    it("has a column only for what some row has", async () => {
      const live = { ...codec, presence: "live", last_reported_at: ago(5) } as Relationship;
      const hq = { id: uuidFor("hq"), name: "hq", label: "Headquarters" } as unknown as Location;
      const placed = components.map((c) => (c.id === PLATFORM ? { ...c, location_id: hq.id } : c));
      const q = await mount({ id: CODEC, rels: { relationships: [live] }, components: placed, locations: [hq], health: { [PLATFORM]: "healthy" } });
      // Where it is has no column: it is under the name, and the codec is somewhere else.
      expect(heads(q)).toEqual(["Name", "Connection", "Record", "Status"]);
      expect(cells(row(q, live))).toEqual(["UCC Platform", "", "dev-42", "healthy"]);
      expect(under(row(q, live))).toBe("Headquarters");
      // What comes through is in the side panel, with room to say it.
      expect(flat(within(await openPanel(q, live)).getByTestId("related-line"))).toBe("Managed by UCC Platform. Values and commands come through.");
      cleanup();
      window.history.replaceState(null, "", "/");
      const nowhere = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(heads(nowhere)).toEqual(["Name", "Connection", "Record", "Status"]);
      expect(under(row(nowhere, live))).toBe("");
    });

    it("says how a thing is, unknown only when nothing has observed it, and nothing when the reader may not read it", async () => {
      const three = ["codec-1", "panel-1", "booking-calendar"].map((name, i) => rel(`dev-${i}`, { downstream: name, downstream_id: uuidFor(name), downstream_label: name }));
      const q = await mount({ rels: { relationships: three }, health: { [CODEC]: "outage", [uuidFor("panel-1")]: "unknown" } });
      expect(three.map((r) => cell(row(q, r), "Status"))).toEqual(["outage", "unknown", ""]);
    });

    it("asks for the health of only those the fleet view does not have, once for them all", async () => {
      const inRoom = { id: uuidFor("boardroom-a"), name: "boardroom-a", health: "degraded", dots: [{ component: CODEC, name: "codec-1", health: "outage", primary: true, shared: false }] };
      const three = ["codec-1", "panel-1", "booking-calendar"].map((name, i) => rel(`dev-${i}`, { downstream: name, downstream_id: uuidFor(name), downstream_label: name }));
      const health = { [uuidFor("panel-1")]: "healthy", [uuidFor("booking-calendar")]: "degraded" };
      const q = await mount({ rels: { relationships: [boardroom, ...three] }, fleet: [inRoom], health });
      const calls = q.server.callsTo("GET", HEALTHS);
      expect(calls.map((c) => asked(c.query).sort())).toEqual([Object.keys(health).sort()]);
      // The fleet view puts the codec in the system, which folds it.
      fold(q, "Boardroom A");
      expect([boardroom, ...three].map((r) => q.queryByTestId(`relationship-${r.id}`) && cell(row(q, r), "Status"))).toEqual(["degraded", "outage", "healthy", "degraded"]);
      cleanup();
      // Nothing to ask for when the view has them all.
      const all = await mount({ rels: { relationships: [boardroom, three[0]!] }, fleet: [inRoom] });
      expect(all.server.callsTo("GET", HEALTHS)).toHaveLength(0);
    });

    // The chips count only the links the reader may read (#4100).
    it.each([
      ["a reader of everything", ["*:read"], true],
      ["a reader of one location", [], false],
    ])("counts what inside a system needs a look only for who sees it all: %s", async (_who, fleet, counted) => {
      const inRoom = (name: string): Comp => ({ id: uuidFor(name), name, label: name, system: "boardroom-a", system_id: uuidFor("boardroom-a"), system_count: 1, actions: [] });
      const bar = rel("dev-1", { downstream: "bar", downstream_id: uuidFor("bar"), downstream_label: "bar" });
      const q = await mount({
        rels: { relationships: [boardroom, bar] },
        components: [...components, inRoom("bar")],
        health: { [uuidFor("bar")]: "outage" },
        routes: { "/auth/me": { ...admin, fleet_permissions: fleet } },
      });
      await waitFor(() => expect(row(q, boardroom).textContent).toContain("not healthy"));
      expect(row(q, boardroom).textContent!.includes("1 not healthy")).toBe(counted);
    });

    it("folds a system's components under it, and says on it that something inside needs a look (#4036)", async () => {
      const inRoom = (name: string): Comp => ({ id: uuidFor(name), name, label: name, system: "boardroom-a", system_id: uuidFor("boardroom-a"), system_count: 1, actions: ["update", "link"] });
      const bar = rel("dev-1", { downstream: "bar", downstream_id: uuidFor("bar"), downstream_label: "bar" });
      const mic = rel("dev-2", { downstream: "mic", downstream_id: uuidFor("mic"), downstream_label: "mic" });
      const q = await mount({
        rels: { relationships: [boardroom, bar, mic] },
        components: [...components, inRoom("bar"), inRoom("mic"), inRoom("screen")],
        approvals: [approvalOf("dev-3", ["screen"])],
        health: { [uuidFor("bar")]: "outage", [uuidFor("mic")]: "healthy" },
      });
      const room = () => row(q, boardroom);
      expect(names(q)).toEqual(["screen", "Boardroom Anot reported yet2 components1 pending1 not healthy"]);
      expect(room().getAttribute("aria-expanded")).toBe("false");
      fold(q, "Boardroom A");
      expect(names(q).map((n) => n.replace("not reported yet", ""))).toEqual(["screen", "Boardroom A2 components1 pending", "bar", "mic"]);
      expect(things(q).map((r) => r.getAttribute("aria-level"))).toEqual(["1", "1", "2", "2"]);
      expect(room().getAttribute("aria-expanded")).toBe("true");
      fireEvent.click(q.getByRole("button", { name: "Collapse Boardroom A" }));
      expect(things(q)).toHaveLength(2);
    });

    // A component in two systems (#4075): the fleet view lists it under both.
    describe("a component in two systems", () => {
      const annex = onSystem("zr-annex", "annex", "Annex");
      const shared = rel("dev-7", { downstream: "bar", downstream_id: uuidFor("bar"), downstream_label: "Bar" });
      const bar: Comp = { id: uuidFor("bar"), name: "bar", label: "Bar", system: "annex", system_id: uuidFor("annex"), system_count: 2, actions: ["update", "link"] };
      const dot = { component: uuidFor("bar"), name: "bar", health: "outage", primary: false, shared: true };
      const inFleet = (...inSystems: string[]) => inSystems.map((n) => ({ id: uuidFor(n), name: n, label: n === "annex" ? "Annex" : "Boardroom A", health: "healthy", dots: [dot] }));
      const alsoIn = (el: Element) => el.querySelector("[data-also-in]")?.textContent ?? "";

      it("is under both, each marked with the other, and is one row to open", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex"), health: {} });
        fold(q, "Boardroom A");
        fold(q, "Annex");
        const lines = things(q).filter((r) => r.getAttribute("data-panel-key") === shared.id || r.querySelector("[data-also-in]"));
        expect(lines).toHaveLength(2);
        expect(new Set(lines.map((r) => r.getAttribute("data-key"))).size).toBe(2);
        expect(lines.map(alsoIn).sort()).toEqual(["also in Annex+1", "also in Boardroom A+1"]);
        // Each system counts it, and it is not a third thing in the list.
        expect(names(q).filter((n) => n.startsWith("Boardroom A") || n.startsWith("Annex")).every((n) => n.includes("1 component"))).toBe(true);
      });

      it("opens the one link from either row, and takes the focus back to the row used", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        fold(q, "Boardroom A");
        fold(q, "Annex");
        const [first, second] = things(q).filter((r) => r.querySelector("[data-also-in]")) as HTMLElement[];
        for (const line of [second!, first!]) {
          line.focus();
          fireEvent.click(line);
          const panel = await screen.findByTestId("related-panel");
          expect(panel).toBeTruthy();
          fireEvent.keyDown(panel, { key: "Escape" });
          await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
          await waitFor(() => expect(document.activeElement).toBe(line));
        }
      });

      it("keeps the arrow keys on one line, never jumping to its other line", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        fold(q, "Boardroom A");
        fold(q, "Annex");
        const all = things(q);
        const at = all.findIndex((r) => r.querySelector("[data-also-in]"));
        (all[at] as HTMLElement).focus();
        fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
        expect(document.activeElement).toBe(all[at + 1]);
        fireEvent.keyDown(document.activeElement!, { key: "ArrowUp" });
        expect(document.activeElement).toBe(all[at]);
      });

      it("is under the linked system when the primary one is not linked, and with no mark when it is in one system", async () => {
        const q = await mount({ rels: { relationships: [annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        fold(q, "Annex");
        expect(names(q).map((n) => n.replace(/\s+/g, " "))).toEqual([expect.stringMatching(/^Annex/), expect.stringMatching(/^Baralso in Boardroom A\+1/)]);
      });

      it("heads both systems, unlinked, when neither is linked, and is last when it is in none", async () => {
        const q = await mount({ rels: { relationships: [shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        expect(names(q).map((n) => n.replace(/1 component.*/, ""))).toEqual(["Annex", "Boardroom A"]);
        expect(names(q)).toHaveLength(2);
        cleanup();
        const none = await mount({ rels: { relationships: [shared] }, components: [...components, { ...bar, system_id: undefined, system_count: 0 }], fleet: [] });
        expect(names(none)[0]).toMatch(/^Bar/);
      });

      it("counts a failing one in each system", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        expect(names(q).map((n) => /1 not healthy/.test(n))).toEqual([true, true]);
      });

      it("is a flat list once, with no mark, while a chip narrows the list", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex") });
        chip(q, "kind:=component");
        await waitFor(() => expect(things(q)).toHaveLength(1));
        expect(things(q)[0]!.querySelector("[data-also-in]")).toBeNull();
      });

      it("names only a system the reader can open: one the fleet view leaves out is not named", async () => {
        const q = await mount({ rels: { relationships: [boardroom, shared] }, components: [...components, bar], fleet: inFleet("boardroom-a") });
        fold(q, "Boardroom A");
        expect(things(q).some((r) => r.querySelector("[data-also-in]"))).toBe(false);
      });

      it("is pending on both systems when a record waits for it", async () => {
        const q = await mount({ rels: { relationships: [boardroom, annex] }, components: [...components, bar], fleet: inFleet("boardroom-a", "annex"), approvals: [approvalOf("dev-9", ["bar"])] });
        expect(names(q).filter((n) => /1 pending/.test(n))).toHaveLength(2);
      });
    });

    it("is walked with the arrows, and a tab stop at a time", async () => {
      const bar = rel("dev-1", { downstream: "bar", downstream_id: uuidFor("bar"), downstream_label: "bar" });
      const inRoom = { id: uuidFor("bar"), name: "bar", label: "bar", system: "boardroom-a", system_id: uuidFor("boardroom-a"), system_count: 1, actions: ["update"] } as Comp;
      const q = await mount({ rels: { relationships: [boardroom, bar, onSystem("zr-annex-1", "annex", "Annex")] }, components: [...components, inRoom] });
      expect(things(q).map((r) => r.getAttribute("tabindex"))).toEqual(["0", "-1"]);
      (things(q)[0] as HTMLElement).focus();
      const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key });
      press("ArrowDown");
      expect(document.activeElement).toBe(row(q, boardroom));
      press("ArrowRight");
      press("ArrowRight");
      expect(document.activeElement).toBe(row(q, bar));
      press("ArrowLeft");
      expect(document.activeElement).toBe(row(q, boardroom));
      press("ArrowLeft");
      expect(q.queryByTestId(`relationship-${bar.id}`)).toBeNull();
      press("Enter");
      expect(await screen.findByTestId("related-panel")).toBeTruthy();
    });

    it("keeps a row, its focus and what is unfolded when the list refreshes", async () => {
      const inRoom = { ...components[1]!, system: "boardroom-a", system_id: uuidFor("boardroom-a") };
      let rels = [codec, boardroom];
      const q = await mount({ components: components.map((c) => (c.id === CODEC ? inRoom : c)), routes: { [COMPONENT_RELS]: () => ({ component: "x", relationships: rels }) } });
      fold(q, "Boardroom A");
      const line = row(q, codec);
      line.focus();
      rels = [codec, rel("dev-43", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" }), boardroom];
      await revalidated([subjectRelationshipsQuery.keyFor("component", PLATFORM)]);
      await waitFor(() => expect(things(q)).toHaveLength(3));
      expect(row(q, codec)).toBe(line);
      expect(document.activeElement).toBe(line);
    });

    it("narrows by chips kept in the address, and is a flat list then", async () => {
      const inRoom = { ...components[1]!, system: "boardroom-a", system_id: uuidFor("boardroom-a") };
      const q = await mount({ rels: { relationships: [codec, boardroom, ...others] }, components: components.map((c) => (c.id === CODEC ? inRoom : c)), unmatched: inbox(annex) });
      chip(q, "kind:=component");
      await waitFor(() => expect(things(q)).toHaveLength(1));
      // A component found on its own, where the page is, shows no location, as in the tree.
      expect(under(row(q, codec))).toBe("");
      expect(q.getByTestId("filter-count").textContent).toBe("1 of 9");
      expect(JSON.parse(new URLSearchParams(window.location.search).get("chips")!)).toEqual([{ key: "kind", op: "eq", values: ["component"] }]);
      fireEvent.click(q.getByRole("button", { name: "remove" }));
      chip(q, "status:=unmatched");
      await waitFor(() => expect(names(q)).toEqual(["zr-annex-1"]));
    });

    it("opens already narrowed from an address with chips", async () => {
      const chips: Chip[] = [{ key: "status", op: "eq", values: ["linked"] }, { key: "kind", op: "eq", values: ["system"] }];
      window.history.replaceState(null, "", `/?chips=${encodeURIComponent(JSON.stringify(chips))}`);
      const q = await mount({ rels: { relationships: [codec, boardroom] }, unmatched: inbox(annex) });
      expect(names(q)).toEqual([expect.stringMatching(/^Boardroom A/)]);
    });

    it("lists what is pending, then what is unmatched, above the links, a record in one place", async () => {
      const waits = { ...annex, key: "ucc-device-id", value: "dev-9" };
      const q = await mount({ rels: { relationships: [boardroom, codec] }, unmatched: inbox(annex, waits), approvals: [approvalOf("dev-9", ["panel-1"])] });
      expect(things(q).map((r) => [r.getAttribute("data-state"), cell(r, "Record")])).toEqual([["pending", "dev-9"], ["unmatched", "zr-annex-1"], ["linked", "zr-boardroom-a"], ["linked", "dev-42"]]);
    });

    it("lists unmatched records only for someone who may update the managing component, and never reads them for anyone else", async () => {
      const q = await mount({ canUpdate: false, rels: { relationships: [boardroom] }, unmatched: inbox(annex) });
      expect(things(q)).toHaveLength(1);
      expect(q.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
      cleanup();
      const only = await mount({ canUpdate: false, unmatched: inbox(annex) });
      expect(only.container.textContent).toBe("No relationships.");
    });

    it("has no count line, and says nothing of what the reader cannot see", async () => {
      const q = await mount({ rels: { relationships: [boardroom] }, unmatched: inbox(annex) });
      expect(q.container.textContent).not.toMatch(/\d+ managed|\d+ unmatched|more you cannot see|hidden/);
    });

    it("finds a plain word in a name, a place, an ID or what an unmatched record says of itself, as it is typed", async () => {
      const room = { id: uuidFor("hq"), name: "hq", label: "Hq Tower" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "annex" ? { ...s, location_id: room.id } : s));
      const lost = { ...annex, value: "lost-1", says: [{ key: "manufacturer", label: "Manufacturer", value: "Acme" }, { key: "model-number", label: "Model number", value: "Kit 5" }] };
      const q = await mount({ rels: { relationships: [boardroom, onSystem("zr-annex-1", "annex", "Annex"), ...others] }, systems: placed, locations: [room], unmatched: inbox(lost) });
      const found = (text: string) => { type(q, text); return names(q).map((n) => n.replace("not reported yet", "")); };
      expect(found("annex")).toEqual(["Annex"]);
      expect(found("zr-boardroom")).toEqual(["Boardroom A"]);
      expect(found("acme")).toEqual(["Acme Kit 5"]);
      expect(found("lost-1")).toEqual(["Acme Kit 5"]);
      expect(found("nothing like it")).toEqual([]);
      expect(q.container.textContent).toContain("Nothing matches the filter.");
      type(q, "");
      chip(q, "location:tower");
      await waitFor(() => expect(names(q).map((n) => n.replace("not reported yet", ""))).toEqual(["Annex"]));
    });

    it("tells two things with one label apart by their full paths, root first", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const sites = ["Hq", "Regional 01"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label, parent_id: campus.id }) as unknown as Location);
      const huddles = sites.map((site) => ({ ...systems[0]!, id: uuidFor(`h-${site.name}`), name: `h-${site.name}`, label: "Huddle 1", location_id: site.id }));
      const bars: Comp[] = huddles.map((s) => ({ id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update", "link"] }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], components: [...components, ...bars], locations: [campus, ...sites] });
      // Neither system is linked itself, so each heads its component with no status.
      expect(things(q).map((r) => [cells(r)[0], under(r), cell(r, "Status")])).toEqual([["Huddle 11 component", "Hq", ""], ["Huddle 11 component", "Regional 01", ""]]);
      type(q, "conferencing");
      // A filtered list is flat, so each component says where it is.
      expect([under(row(q, rels[0]!)), under(row(q, rels[1]!))]).toEqual(["Hq", "Regional 01"]);
    });

    it("still says where two systems are when each is named for its location", async () => {
      const sites = ["Hq", "Regional 01"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label }) as unknown as Location);
      const rooms = sites.map((site) => ({ id: uuidFor(`room-${site.name}`), name: `room-${site.name}`, label: "Huddle 1", parent_id: site.id }) as unknown as Location);
      const huddles = rooms.map((room) => ({ ...systems[0]!, id: uuidFor(`h-${room.name}`), name: `h-${room.name}`, label: "Huddle 1", location_id: room.id }));
      const rels = huddles.map((s) => onSystem(`zr-${s.name}`, s.name, s.label));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], locations: [...sites, ...rooms] });
      expect(things(q).map(under)).toEqual(["Hq / Huddle 1", "Regional 01 / Huddle 1"]);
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
      expect(how(row(q, room))).toBe("Schedules Boardroom A");
      expect(flat(within(await openPanel(q, room)).getByTestId("related-line"))).toContain("Values come through.");
      cleanup();
      window.history.replaceState(null, "", "/");
      const onRoom = await mount({ kind: "system", systemRels: { relationships: [room, onSystem("zr-boardroom-a", "boardroom-a")] } });
      expect(things(onRoom).map(how)).toEqual(["Scheduled by Booking Calendar", "Managed by ucc-platform"]);
    });

    it("puts what this one relies on first, then the rest, and a thing joined in two ways on a row for each (#4036)", async () => {
      const up = rel("dev-1", { upstream: "outer", upstream_label: "Outer Platform", upstream_id: uuidFor("outer"), downstream: "ucc-platform", downstream_id: PLATFORM });
      const runs = rel("dev-42", { downstream_label: "Codec 1" });
      const books = rel("cal-42", { type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_label: "Codec 1", key: "room-calendar-id" });
      const q = await mount({ rels: { relationships: [books, runs, up] } });
      expect(things(q).map((r) => [cells(r)[0]!.replace("not reported yet", ""), how(r), cell(r, "Record")])).toEqual([
        ["Outer Platform", "Managed by Outer Platform", "dev-1"],
        ["Codec 1", "Manages Codec 1", "dev-42"],
        ["Codec 1", "Schedules Codec 1", "cal-42"],
      ]);
    });

    it("has no End or Manage on a row: End is in the side panel, at its foot", async () => {
      const panelRel = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [panelRel] }, unmatched: inbox(annex) });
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
      expect(how(row(q, managed))).toMatch(/^Managed by /);
      // The name is not a second target: the link to its page is in the panel.
      expect(within(row(q, managed)).queryByRole("link")).toBeNull();
      const panel = await openPanel(q, managed);
      expect(flat(within(panel).getByTestId("related-line"))).toMatch(/^Managed by UCC Platform\./);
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

    it("says nothing about time for a manager the reader cannot open (ADR-4472)", async () => {
      const closed = rel("dev-42", { upstream_id: undefined, presence: undefined, last_reported_at: undefined });
      const q = await mount({ id: CODEC, rels: { relationships: [closed] } });
      expect(within(row(q, closed)).queryByTestId("freshness")).toBeNull();
      expect(flat(row(q, closed))).not.toContain("not reported yet");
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
      expect(how(row(q, managed))).toMatch(/^Managed by /);
      // The managing component is a link in the panel, beside the thing this page is.
      await openPanel(q, managed);
      expect(screen.getByTestId("related-manager").getAttribute("href")).toBe(`/components/${PLATFORM}?tab=relationships`);
      // Its title is the system's, so its icon is too, and not the managing component's.
      expect(screen.getByRole("dialog").querySelector("[data-subject]")?.getAttribute("data-subject")).toBe("system");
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

    it("opens a system's page from its row's panel", async () => {
      const q = await mount({ rels: bound });
      await openPanel(q, boardroom);
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}?tab=relationships`);
    });

    it("lists systems before components in none of them, and two records of one thing on one row", async () => {
      const codec = rel("dev-42", { downstream_label: "Codec 1" });
      const q = await mount({ rels: { relationships: [codec, onSystem("zr-huddle-north", "huddle-north", "Huddle North"), rel("zr-9", { key: "ucc-room-id", downstream_label: "Codec 1" }), boardroom] } });
      expect(things(q).map((r) => [cells(r)[0]!.replace("not reported yet", ""), cell(r, "Record")])).toEqual([["Boardroom A", "zr-boardroom-a"], ["Huddle North", "zr-huddle-north"], ["Codec 1", "dev-42, zr-9"]]);
    });

    it("shows no location for a thing where this page is, and the nearest one for a thing elsewhere", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const sites = ["Lobby", "Vault"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase(), label, parent_id: campus.id }) as unknown as Location);
      const at = (name: string, site: Location) => components.map((c) => (c.name === name ? { ...c, location_id: site.id } : c)).find((c) => c.name === name)!;
      const moved = [at("ucc-platform", sites[0]!), at("codec-1", sites[0]!), at("panel-1", sites[1]!)];
      const all = components.map((c) => moved.find((p) => p.id === c.id) ?? c);
      const near = rel("dev-1", { downstream_label: "Codec 1" });
      const far = rel("dev-2", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [near, far] }, components: all, locations: [campus, ...sites] });
      expect([under(row(q, near)), under(row(q, far))]).toEqual(["", "Vault"]);
      fireEvent.keyDown(document.body, { key: "Tab" });
      within(row(q, far)).getByTestId("row-location").focus();
      expect((await screen.findByRole("tooltip")).textContent).toBe("Campus / Vault");
    });

    it("says where a component under a system is only when that is not where the system is", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const sites = ["Lobby", "Vault"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase(), label, parent_id: campus.id }) as unknown as Location);
      const [lobby, vault] = sites as [Location, Location];
      const inLobby = systems.map((s) => (s.name === "boardroom-a" ? { ...s, location_id: lobby.id, location: lobby.name } : s));
      // The page itself is in the Vault, so a row under the system is held to the system, not the page.
      const all = components.map((c) => {
        if (c.name === "ucc-platform") return { ...c, location_id: vault.id };
        if (c.name === "codec-1") return { ...c, location_id: vault.id, system: "boardroom-a", system_id: uuidFor("boardroom-a"), system_count: 1 };
        if (c.name === "panel-1") return { ...c, location_id: lobby.id, system: "boardroom-a", system_id: uuidFor("boardroom-a"), system_count: 1 };
        return c;
      });
      const away = rel("dev-1", { downstream_label: "Codec 1" });
      const home = rel("dev-2", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [away, home] }, components: all, systems: inLobby, locations: [campus, ...sites] });
      fold(q, "Boardroom A");
      expect([under(row(q, away)), under(row(q, home))]).toEqual(["Vault", ""]);
      fireEvent.keyDown(document.body, { key: "Tab" });
      within(row(q, away)).getByTestId("row-location").focus();
      expect((await screen.findByRole("tooltip")).textContent).toBe("Campus / Vault");
    });

    it("orders systems as a person counts, Huddle 2 before Huddle 10", async () => {
      const huddles = ["Huddle 2", "Huddle 10", "Huddle 1"].map((label) => onSystem(label, label.toLowerCase().replace(" ", "-"), label));
      const q = await mount({ rels: { relationships: huddles } });
      expect(names(q).map((n) => /Huddle \d+/.exec(n)?.[0])).toEqual(["Huddle 1", "Huddle 2", "Huddle 10"]);
    });

    it("says where a system is under its name, with the whole path on the tip", async () => {
      const room = { id: uuidFor("room-12-01"), name: "hq-tower-12-01", label: "Hq Tower 12 01" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "boardroom-a" ? { ...s, label: "Curie", location_id: room.id, location: room.name } : s));
      const curie = onSystem("zr-boardroom-a", "boardroom-a", "Curie");
      const q = await mount({ systems: placed, locations: [room], rels: { relationships: [curie] } });
      expect(under(row(q, curie))).toBe("Hq Tower 12 01");
      // A tip lies over the row above its own, which stays there to be clicked.
      const cut = within(row(q, curie)).getByTestId("row-location");
      fireEvent.pointerEnter(cut, { pointerType: "mouse" });
      fireEvent.pointerMove(cut, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).className).toContain("tip-through");
    });

    it("tells components that share a label apart by the system each is in, in the picker too", async () => {
      const bars: Comp[] = ["boardroom-a", "annex"].map((system) => ({
        id: uuidFor(`bar-${system}`), name: `bar-${system}`, label: "Conferencing Bar", system, system_id: uuidFor(system), system_count: 1, actions: ["update", "link"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, unmatched: inbox(annex), components: [...components, ...bars] });
      expect(names(q).slice(1)).toEqual(["Annex1 component", "Boardroom A1 component"]);
      const panel = await openUnmatched(q);
      fireEvent.click(within(panel).getByRole("button", { name: "Manage zr-annex-1" }));
      const options = [...within(panel).getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("Conferencing Bar · Annex");
      expect(options).toContain("Conferencing Bar · Boardroom A");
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

    it("says of an unmatched record what it is on its row, and when it was heard and what it sent in its panel", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      const line = q.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect([cells(line)[0], cell(line, "Record"), cell(line, "Status")]).toEqual(["zr-annex-1", "zr-annex-1", "unmatched"]);
      const panel = await openUnmatched(q);
      expect(flat(panel)).toContain("Heard12 times");
      expect(flat(panel)).toContain("Last heard40s ago");
      expect(flat(panel)).toContain("participant-count");
    });

    describe("what the driver's match says", () => {
      const codec9 = { ...annex, key: "ucc-device-id", value: "dev-9",
        says: [{ key: "manufacturer", label: "Manufacturer", value: "Acme" }, { key: "model-number", label: "Model number", value: "Kit 5" }, { key: "serial-number", label: "Serial number", value: "SN1" }],
        match: { outcome: "several", found: 2, differs_from_link: false, matched_on: { field: "Serial number", value: "SN1" }, also_on: [], also_on_count: 0, also_on_hidden: 0, pending: true, rejected: false,
          candidates: [{ kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" }] } };

      it("says what an unmatched thing is, and in its panel what was compared, naming only those the server named", async () => {
        const q = await mount({ rels: bound, unmatched: inbox(codec9) });
        expect(cells(q.getByTestId("unmatched-ucc-device-id-dev-9"))[0]).toBe("Acme Kit 5");
        const panel = await openUnmatched(q, "dev-9", "ucc-device-id");
        // Its title is what its row reads by. The ID is under it.
        expect(flat(screen.getByRole("dialog").querySelector("h2")!)).toBe("Acme Kit 5");
        expect(flat(panel)).toContain("IDdev-9");
        expect(lines(panel)).toEqual(["Serial number SN1", "Codec 1 and more"]);
        expect(within(within(panel).getByTestId("matched-on")).getByRole("link", { name: "Codec 1" }).getAttribute("href")).toBe(`/components/${CODEC}`);
        expect(within(panel).getByText("SN1").className).toContain("whitespace-nowrap");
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
        ["another has it and is linked", { outcome: "shared", found: 1, also_on: ["d1"], also_on_count: 1, also_on_hidden: 0 }, ["Serial number SN1", "also on d1"]],
        ["a person ended the link", { outcome: "unlinked", found: 1 }, ["Serial number SN1", "link ended by a person"]],
        ["a person rejected it", { outcome: "matched", found: 1, rejected: true }, ["Serial number SN1", "rejected"]],
        ["a component with two values", { outcome: "disagrees", found: 1 }, ["Serial number SN1", "two values on Codec 1"]],
        ["a component that manages the service", { outcome: "loop", found: 1 }, ["Serial number SN1", "Codec 1 manages this service"]],
        ["one the reader cannot see", { outcome: "loop", found: 1, candidates: [] }, ["Serial number SN1", "manages this service"]],
        ["the service left it out", { outcome: "no_field", found: 0, matched_on: { field: "Serial number or MAC address", value: "" } }, ["Serial number or MAC address", "not reported"]],
      ])("states the facts of %s, a line each", async (_, over, want) => {
        const q = await mount({ rels: bound, unmatched: inbox({ ...codec9, match: { ...codec9.match, pending: false, ...over } }) });
        expect(lines(await openUnmatched(q, "dev-9", "ucc-device-id"))).toEqual(want);
      });

      it("says once that a component with no location matches nothing", async () => {
        const nowhere = (value: string) => ({ ...codec9, value, match: { ...codec9.match, outcome: "no_location", found: 0, candidates: [], pending: false, matched_on: { field: "", value: "" } } });
        const q = await mount({ rels: bound, unmatched: inbox(nowhere("dev-8"), nowhere("dev-9")) });
        expect(q.getAllByText(/^This component has no location/)).toHaveLength(1);
        expect(within(await openUnmatched(q, "dev-9", "ucc-device-id")).queryByTestId("matched-on")).toBeNull();
      });

      it("names what a first match found, and links it from its panel too (#3889)", async () => {
        const first = { ...codec9, match: { ...codec9.match, outcome: "matched" as const, found: 1, candidates: [
          { kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" },
        ] } };
        let made: Req | undefined;
        const q = await mount({ rels: bound, unmatched: inbox(first), routes: { [MAKE]: (req: Req) => ((made = req), rel("dev-9")) } });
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

      const matched = (over: object = {}, r: Partial<Relationship> = {}) =>
        rel("dev-42", { by: "match", last_reported_at: ago(5), ...r, match: { outcome: "matched", found: 1, candidates: [], differs_from_link: false, matched_on: { field: "Serial number", value: "SN1" }, also_on: [], also_on_count: 0, also_on_hidden: 0, pending: false, rejected: false, ...over } } as Partial<Relationship>);

      it("says in the panel that the driver's match made a link, and by which field", async () => {
        const r = matched();
        const other = rel("dev-43", { downstream: "panel-2", downstream_id: uuidFor("panel-2"), downstream_label: "Panel 2" });
        const q = await mount({ rels: { relationships: [r, other] } });
        expect(flat(row(q, r))).not.toMatch(/match/i);
        expect(flat(await openPanel(q, r))).toContain("Linked by the driver's match, on serial number");
        fireEvent.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
        expect(flat(await openPanel(q, other))).not.toContain("Linked by the driver's match");
      });

      it("marks a link the match now disagrees with, links what it finds instead in the panel, and lists the move as pending", async () => {
        const r = matched({ differs_from_link: true, pending: true, candidates: [{ kind: "component", id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1" }] });
        const move = approvalOf("dev-42", ["panel-1"], { kind: "link_move", current: { kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" } });
        const q = await mount({ rels: { relationships: [r] }, approvals: [move] });
        expect(within(row(q, r)).getByTestId("match-differs").textContent).toBe("match differs");
        expect(things(q).map((x) => x.getAttribute("data-state"))).toEqual(["pending", "linked"]);
        const facts = within(await openPanel(q, r)).getByTestId("match-facts");
        expect(lines(facts)).toEqual(["Serial number SN1", "matches Panel 1", "Approvals"]);
        fireEvent.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
        fireEvent.click(q.getByTestId("approval-link_move-dev-42"));
        expect(flat(await screen.findByTestId("pending-panel"))).toContain("Linked nowCodec 1");
      });

      it("says another record has it too, on a link that does not say which", async () => {
        const r = matched({ outcome: "shared", differs_from_link: true });
        const q = await mount({ rels: { relationships: [r] } });
        expect(lines(within(await openPanel(q, r)).getByTestId("match-facts"))).toEqual(["Serial number SN1", "also on another record"]);
      });

      it("says that ending a matched link keeps it from linking there again", async () => {
        const r = matched();
        const q = await mount({ rels: { relationships: [r] } });
        const asked = answerConfirms(false);
        await openPanel(q, r);
        fireEvent.click(screen.getByRole("button", { name: /^End/ }));
        await waitFor(() => expect(asked).toHaveBeenCalledWith(expect.stringContaining("The driver's match will not link it to codec-1 again")));
      });
    });

    it("shows a managing component whose records are all unmatched", async () => {
      const q = await mount({ unmatched: inbox(annex) });
      expect(names(q)).toEqual(["zr-annex-1"]);
    });

    it("manages an unmatched record from its panel, and the row is a link", async () => {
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
      const manySystems: System[] = many.map((r) => ({ id: r.downstream_id!, name: r.downstream, label: r.downstream_label, member_count: 1, actions: ["update"] }));

      it("shows the first 50, then more on request, what needs a person first, and keeps its place through a refresh", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        expect(things(q)).toHaveLength(50);
        expect(things(q).filter((r) => r.getAttribute("data-state") === "unmatched")).toHaveLength(40);
        fireEvent.click(q.getByRole("button", { name: "Show 50 more of 50" }));
        expect(things(q)).toHaveLength(100);
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
        await revalidated([subjectRelationshipsQuery.keyFor("component", PLATFORM)]);
        expect(things(q)).toHaveLength(100);
      });

      it("starts a new filter from the top, however far the list was opened", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        fireEvent.click(q.getByRole("button", { name: "Show 50 more of 50" }));
        type(q, "zr-");
        await waitFor(() => expect(things(q)).toHaveLength(50));
        // From one filter to the next too, not only from none.
        fireEvent.click(q.getByRole("button", { name: "Show 50 more of 50" }));
        expect(things(q)).toHaveLength(100);
        type(q, "zr");
        await waitFor(() => expect(things(q)).toHaveLength(50));
        type(q, "zr-room-060");
        expect(things(q)).toHaveLength(1);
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
      expect(flat(within(panel).getByTestId("related-line"))).toMatch(/^Managed by UCC Platform\./);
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
      fold(fromManager, "Boardroom A");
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
        await waitFor(() => expect(document.activeElement).toBe(row(q, managed)));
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
      expect(how(row(q, managed))).toMatch(/^Managed by /);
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
      // The line under the name tells them apart; the name stays the name.
      expect(under(lines[0]!)).toContain("codec-1");
      expect(under(lines[1]!)).toContain("codec-2");
      for (const l of lines) expect(cells(l)[0]).toBe("Codec 1");
    });

    it("finds a thing by any record of it, and lists it once", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id" });
      const many = Array.from({ length: 12 }, (_, i) => rel(`other-${i}`, { downstream: `bar-${i}`, downstream_id: uuidFor(`bar-${i}`), downstream_label: `Bar ${i}` }));
      const q = await mount({ rels: { relationships: [managed, byRoom, ...many] } });
      // Two relationships with one codec, and twelve with bars: thirteen things.
      expect(things(q)).toHaveLength(13);
      type(q, "zr-9");
      expect(names(q)).toEqual([expect.stringMatching(/^codec-1/)]);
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
      expect(within(panel).queryByText(/Its values are kept/)).toBeNull();
      expect(await tipOf(within(panel).getByRole("button", { name: "More about unmatched" }))).toBe("Not matched to a system or component yet. Its values are kept, and show there once it is matched.");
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
      const panel = await openUnmatched(q);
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
      const panel = await openUnmatched(q);
      expect(within(panel).queryByRole("table")).toBeNull();
      expect(within(panel).getByText("participant-count")).toBeTruthy();
    });

    it("names the other record of two that have one serial number", async () => {
      const twin = (value: string, other: string) => ({
        ...annex, key: "ucc-device-id", value, values: [],
        says: [{ key: "serial-number", label: "Serial number", value: "SN2" }],
        match: { outcome: "shared", found: 1, differs_from_link: false, matched_on: { field: "Serial number", value: "SN2" },
          also_on: [other], also_on_count: 1, also_on_hidden: 0, pending: false, rejected: false, candidates: [] },
      });
      const q = await mount({ rels: { relationships: [rel("dev-42")] }, unmatched: inbox(twin("dev-7", "dev-8"), twin("dev-8", "dev-7")) });
      expect(lines(await openUnmatched(q, "dev-7", "ucc-device-id"))).toEqual(["Serial number SN2", "also on dev-8"]);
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

  describe("what is pending", () => {
    const APPROVE = "POST /approvals:approve";
    it("says once what the reader is missing on this component, and in a row's panel what is missing on what it links to", async () => {
      const [bar, cloud] = [{ kind: "component" as const, id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1" }, { kind: "component" as const, id: PLATFORM, name: "ucc-platform", label: "UCC Platform" }];
      const barred = approvalOf("dev-9", ["panel-1"], { can_approve: false, missing: [
        { end: "upstream", permission: "command:issue", on: cloud },
        { end: "downstream", permission: "component:update", on: bar },
        { end: "downstream", permission: "command:issue", on: bar },
      ] });
      const q = await mount({ approvals: [barred, approvalOf("dev-8", ["codec-1"])] });
      expect(q.getByTestId("approvals-missing").textContent).toBe("Missing command:issue on UCC Platform");
      expect((q.getByRole("checkbox", { name: "Pick dev-9" }) as HTMLInputElement).disabled).toBe(true);
      fireEvent.click(q.getByRole("checkbox", { name: "Pick every pending row" }));
      expect(q.getByTestId("picked-count").textContent).toBe("1 picked");
      fireEvent.click(q.getByTestId("approval-first_match-dev-9"));
      const panel = await screen.findByTestId("pending-panel");
      expect(within(panel).getAllByTestId("approval-missing").map((x) => x.textContent)).toEqual(["Missing component:update, command:issue on Panel 1"]);
      expect(screen.queryByRole("button", { name: /^(Approve|Reject)$/ })).toBeNull();
    });

    // A link to a system may also fill a slot there (#3756): the panel says which, from the
    // service's page and from the system's own.
    it.each([["the platform's page", {}], ["the system's page", { kind: "system", id: uuidFor("boardroom-a") } as const]])("names the slot a system's link would fill, on %s", async (_, page) => {
      const to = (name: string, slot?: object) => ({ kind: "system" as const, id: uuidFor(name), name, label: name === "annex" ? "Annex" : "Boardroom A", slot });
      const item = approvalOf("zr-1", [], { choices: [to("boardroom-a", { name: "meetings", label: "Meeting service" })] } as Partial<Approval>);
      const q = await mount({ ...page, approvals: [item] });
      fireEvent.click(q.getByTestId("approval-first_match-zr-1"));
      expect(flat(await screen.findByTestId("pending-panel"))).toContain("SlotMeeting service");
    });

    it("names no slot for a link that fills none, and that of a choice once it is chosen", async () => {
      const to = (name: string, slot?: object) => ({ kind: "system" as const, id: uuidFor(name), name, label: name === "annex" ? "Annex" : "Boardroom A", slot });
      const item = approvalOf("zr-1", ["a", "b"], { choices: [to("boardroom-a"), to("annex", { name: "meetings", label: "Meeting service" })] } as Partial<Approval>);
      const q = await mount({ approvals: [item] });
      fireEvent.click(q.getByTestId("approval-ambiguous_match-zr-1"));
      const panel = await screen.findByTestId("pending-panel");
      expect(flat(panel)).not.toContain("Slot");
      fireEvent.click(within(panel).getByRole("radio", { name: /Annex/ }));
      await waitFor(() => expect(flat(panel)).toContain("SlotMeeting service"));
    });

    it("links an ambiguous match to the one chosen in its row's menu", async () => {
      let sent: unknown;
      const q = await mount({ approvals: [approvalOf("dev-9", ["codec-1", "panel-1"])], routes: { [APPROVE]: (req: Req) => ((sent = req.body), { results: [{ id: "item-dev-9", outcome: "approved" }] }) } });
      expect(names(q)).toEqual(["Acme Kit 52 matches"]);
      fireEvent.click(q.getByRole("checkbox", { name: "Pick dev-9" }));
      // Picked with no choice yet, it can be rejected and not approved.
      expect(q.getByRole("button", { name: "Approve" }).getAttribute("aria-disabled")).toBe("true");
      expect(q.getByRole("button", { name: "Reject 1" }).getAttribute("aria-disabled")).toBeNull();
      const trigger = q.getByRole("button", { name: "2 matches for dev-9" });
      fireEvent.keyDown(trigger, { key: "Enter" });
      fireEvent.click(trigger);
      const item = await screen.findByRole("menuitem", { name: "Panel 1" });
      fireEvent.keyDown(item, { key: "Enter" });
      await waitFor(() => expect(names(q)).toEqual(["Panel 11 of 2"]));
      fireEvent.click(await q.findByRole("button", { name: "Approve 1" }));
      await waitFor(() => expect(sent).toEqual({ items: [{ id: "item-dev-9", choice: uuidFor("panel-1") }] }));
    });

    it("has the same choice in the side panel, with where each one is, and approves from there", async () => {
      let sent: unknown;
      const placed = components.map((c) => (c.id === uuidFor("panel-1") ? { ...c, system: "annex", system_id: uuidFor("annex") } : c));
      const q = await mount({ components: placed, approvals: [approvalOf("dev-9", ["codec-1", "panel-1"])], routes: { [APPROVE]: (req: Req) => ((sent = req.body), { results: [{ id: "item-dev-9", outcome: "approved" }] }) } });
      fireEvent.click(q.getByTestId("approval-ambiguous_match-dev-9"));
      const panel = await screen.findByTestId("pending-panel");
      expect(flat(panel)).toContain("Panel 1Annex");
      const go = () => within(screen.getByRole("dialog")).getByRole("button", { name: "Approve" }) as HTMLButtonElement;
      expect(go().disabled).toBe(true);
      fireEvent.click(within(panel).getByRole("radio", { name: /^Panel 1/ }));
      await waitFor(() => expect(go().disabled).toBe(false));
      fireEvent.click(go());
      await waitFor(() => expect(sent).toEqual({ items: [{ id: "item-dev-9", choice: uuidFor("panel-1") }] }));
      await waitFor(() => expect(screen.queryByTestId("pending-panel")).toBeNull());
    });

    it("on a candidate's own page, is the platform that would manage it, and says the record fits another too", async () => {
      let sent: unknown;
      const q = await mount({ id: CODEC, approvals: [approvalOf("dev-9", ["codec-1", "panel-1"])], routes: { [APPROVE]: (req: Req) => ((sent = req.body), { results: [{ id: "item-dev-9", outcome: "approved" }] }) } });
      expect([names(q), how(things(q)[0]!)]).toEqual([["UCC Platform"], "Managed by UCC Platform"]);
      fireEvent.click(things(q)[0]!);
      expect(flat(await screen.findByTestId("pending-panel"))).toContain("Matches2 things");
      expect(await tipOf(within(screen.getByRole("dialog")).getByRole("button", { name: "More about Matches" }))).toBe("Approving links it to this one, and rejecting turns it down for all of them.");
      fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Approve" }));
      await waitFor(() => expect(sent).toEqual({ items: [{ id: "item-dev-9", choice: CODEC }] }));
    });

    it("picks only rows the chips leave, and decides none that is out of sight", async () => {
      const q = await mount({ approvals: [approvalOf("dev-8", ["codec-1"]), approvalOf("dev-9", ["panel-1"])] });
      fireEvent.click(q.getByRole("checkbox", { name: "Pick every pending row" }));
      expect(q.getByRole("button", { name: "Approve 2" })).toBeTruthy();
      type(q, "dev-9");
      await waitFor(() => expect(q.getByRole("button", { name: "Approve 1" })).toBeTruthy());
    });

    it("ticks a pending row with Space and opens it with Enter", async () => {
      const q = await mount({ approvals: [approvalOf("dev-9", ["panel-1"])] });
      (things(q)[0] as HTMLElement).focus();
      fireEvent.keyDown(document.activeElement!, { key: " " });
      expect(things(q)[0]!.getAttribute("aria-selected")).toBe("true");
      fireEvent.keyDown(document.activeElement!, { key: "Enter" });
      expect(await screen.findByTestId("pending-panel")).toBeTruthy();
    });

    it("is read for a system by the system, and never for someone who may update no component", async () => {
      const room = approvalOf("R-1", [], { choices: [{ kind: "system", id: uuidFor("boardroom-a"), name: "boardroom-a", label: "Boardroom A" }], found: 1 });
      const q = await mount({ kind: "system", approvals: [room] });
      expect([names(q), cell(things(q)[0]!, "Status")]).toEqual([["UCC Platform"], "pending"]);
      expect(q.server.callsTo("GET", "/approvals").map((c) => c.query)).toEqual([`?system=${uuidFor("boardroom-a")}`]);
      cleanup();
      const viewer = await mount({ kind: "system", canDecide: false });
      expect(viewer.server.callsTo("GET", "/approvals")).toHaveLength(0);
    });
  });

  describe("polling", () => {
    // A platform's list can be megabytes, and what is on it moves slowly.
    it("reads a list of more than a thousand less often, and what is pending as often as ever", async () => {
      vi.useFakeTimers();
      const relationships = Array.from({ length: 1_001 }, (_, i) => rel(`dev-${i}`, { downstream: `codec-${i}`, downstream_id: uuidFor(`codec-${i}`) }));
      const q = await mount({ settle: false, canDecide: true, rels: { relationships } });
      const calls = (path: string) => q.server.callsTo("GET", path).length;
      const [rels, pending] = [`/components/${PLATFORM}/relationships`, "/approvals"];
      await vi.advanceTimersByTimeAsync(20_100);
      expect(calls(rels)).toBe(1);
      expect(calls(pending)).toBe(5);
      await vi.advanceTimersByTimeAsync(10_100);
      expect(calls(rels)).toBe(2);
    });

    // Both reads keep polling whichever answers first: the poll is decided by one fact over
    // both, so the read that landed while the other was still out learns when that lands.
    it.each([
      ["the unmatched records when they answered before the relationships did", "unmatched", [], [annex]],
      ["the relationships when they answered before the unmatched records did", "relationships", [onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A")], []],
    ] as const)("keeps %s", async (_, first, relationships, records) => {
      vi.useFakeTimers();
      const hits = { relationships: 0, unmatched: 0 };
      let releaseSecond = () => {};
      const second = new Promise<void>((r) => { releaseSecond = r; });
      const read = (which: "relationships" | "unmatched", body: unknown) => async () => {
        hits[which]++;
        if (which !== first && hits[which] === 1) await second;
        return body;
      };
      await mount({ settle: false, routes: { [COMPONENT_RELS]: read("relationships", { relationships }), [UNMATCHED]: read("unmatched", { component: "x", records }) } });
      await vi.advanceTimersByTimeAsync(50);
      releaseSecond();
      await vi.advanceTimersByTimeAsync(50);
      expect(hits).toEqual({ relationships: 1, unmatched: 1 });
      await vi.advanceTimersByTimeAsync(5_100);
      expect(hits).toEqual({ relationships: 2, unmatched: 2 });
    });

    it("does not poll the records of a component with none, and polls what it is linked to: a cable can be recorded from the other end", async () => {
      vi.useFakeTimers();
      const { server } = await mount({ settle: false });
      await vi.advanceTimersByTimeAsync(5_200);
      expect(server.callsTo("GET", `/components/${PLATFORM}/relationships`)).toHaveLength(2);
      expect(server.callsTo("GET", `/components/${PLATFORM}/unmatched`)).toHaveLength(1);
      // What is pending may come at any time.
      expect(server.callsTo("GET", "/approvals")).toHaveLength(2);
    });
  });

  describe("states", () => {
    it("draws nothing while it loads, and no empty box", async () => {
      const q = await mount({ settle: false, rels: { relationships: [rel("dev-42")] } });
      expect(q.container.textContent).toBe("");
      await q.server.settle();
      expect(q.getByTestId("relationships")).toBeTruthy();
    });

    it("says there are none on a quiet component, with a way to add one for someone who may, and reads no list for it", async () => {
      const q = await mount({ rels: { relationships: [] }, unmatched: inbox() });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("No relationships.Add relationship");
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations"].includes(c.path))).toEqual([]);
      cleanup();
      const viewer = await mount({ canUpdate: false });
      expect(viewer.container.textContent).toBe("No relationships.");
    });

    // Every component is a member of some system, and a system has its
    // members: those rows are no card's, so they draw nothing and read no list.
    it("says there are none, and reads no list, when its only rows are memberships", async () => {
      const member = rel("", { type: "membership", upstream: "codec-1", upstream_id: CODEC, upstream_label: "Codec 1", upstream_verb: "member of", downstream_verb: "has member", downstream_kind: "system", downstream: "boardroom-a", downstream_id: uuidFor("boardroom-a"), key: undefined, value: undefined, upstream_instance: undefined, comes_through: [] });
      const q = await mount({ id: CODEC, rels: { relationships: [member] } });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("No relationships.Add relationship");
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations"].includes(c.path))).toEqual([]);
    });

    it("says there are none on a quiet system", async () => {
      const q = await mount({ kind: "system", systemRels: { relationships: [] } });
      expect(q.container.textContent).toBe("No relationships.");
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
      await waitFor(() => expect(things(q).map(how)).toEqual(["Managed by UCC Platform"]));
      expect(q.queryByRole("alert")).toBeNull();
    });
  });
});

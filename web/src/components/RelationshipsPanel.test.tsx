import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, screen, waitFor, within } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Relationship } from "../lib/relationships";
import { CATALOG_LIST } from "../lib/relationships.testkit";
import type { ApprovalBody } from "../api/api.gen";
import type { FleetView } from "../lib/fleet";
import { type UnmatchedRecords } from "../lib/service_records";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Location } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { ago as agoMs, freezeClock } from "../testing/clock";


// The Relationships card on a component's or a system's page (#3633, #3634,
// #3739, Epic #3624): one row per thing with a badge for each relationship from
// this page's side, a service's records under it (observed, and Unmatched), what
// powers and connects it with the outlet or port, making and ending one, and
// nothing at all on a quiet page. A fake API server answers the
// reads and the writes, and a write's refetch answers with the server's state
// after it, so a test sees the row move the way an operator does.
freezeClock();
const ago = (s: number) => agoMs(s * 1000);

const PLATFORM = uuidFor("ucc-platform");
const CODEC = uuidFor("codec-1");

type Body = { relationships: Relationship[]; hidden_downstreams?: number; hidden_upstreams?: number };

const rel = (value: string, over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor(`rel-${over.type ?? "observation"}-${value}`),
    type: "observation",
    by: "hand",
    upstream_kind: "component",
    upstream: "ucc-platform",
    upstream_label: "UCC Platform",
    upstream_id: PLATFORM,
    upstream_instance: value,
    upstream_verb: "observes",
    downstream_kind: "component",
    downstream: "codec-1",
    downstream_id: CODEC,
    downstream_verb: "observed by",
    key: "ucc-device-id",
    value,
    created_at: ago(3600),
    ...over,
  }) as Relationship;
const managed = (value: string, over: Partial<Relationship> = {}) =>
  rel(value, { type: "management", upstream_verb: "manages", downstream_verb: "managed by", ...over });
const onSystem = (value: string, name: string, label?: string, over: Partial<Relationship> = {}) =>
  rel(value, { key: "ucc-room-id", downstream_kind: "system", downstream: name, downstream_id: uuidFor(name), downstream_label: label, upstream_label: undefined, ...over });

const annex = { key: "ucc-room-id", value: "zr-annex-1", count: 12, first_heard_at: ago(600), last_heard_at: ago(40), keys_carried: ["meeting-active", "participant-count"] };
const inbox = (...records: object[]): UnmatchedRecords => ({ component: PLATFORM, records: records as UnmatchedRecords["records"] });

const systems: System[] = [
  { id: uuidFor("boardroom-a"), name: "boardroom-a", label: "Boardroom A", member_count: 2, actions: ["update"] },
  { id: uuidFor("annex"), name: "annex", label: "Annex", member_count: 1, actions: ["update"] },
];
const components: Comp[] = [
  { id: PLATFORM, name: "ucc-platform", label: "UCC Platform", system_count: 0, actions: ["update"] },
  { id: CODEC, name: "codec-1", label: "Codec 1", system_count: 1, actions: ["update"] },
  { id: uuidFor("panel-1"), name: "panel-1", label: "Panel 1", system_count: 1, actions: ["update"] },
];
const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

// Health as the fleet view's dots carry it: the codec is fine, the switch is down.
const fleet = {
  locations: [],
  systems: [
    {
      id: uuidFor("sys"),
      name: "boardroom-a",
      health: "degraded",
      dots: [
        { component: CODEC, health: "healthy" },
        { component: uuidFor("switch-1"), health: "outage" },
      ],
    },
  ],
} as unknown as FleetView;

const COMPONENT_RELS = "/components/{name}/relationships";
const SYSTEM_RELS = "/systems/{name}/relationships";
const UNMATCHED = "/components/{name}/unmatched";
const MAKE = "POST /relationships";
const END = "DELETE /relationships/{id}";

async function mount(opts: {
  kind?: "component" | "system";
  id?: string;
  rels?: Body;
  systemRels?: { relationships: Relationship[]; hidden?: number };
  unmatched?: UnmatchedRecords;
  canUpdate?: boolean;
  canDecide?: boolean;
  proposals?: ApprovalBody[];
  // The source an endpoint's gate names as the upstream holding it.
  holdBy?: string;
  settle?: boolean;
  systems?: System[];
  components?: Comp[];
  locations?: Location[];
  routes?: Table;
} = {}) {
  const kind = opts.kind ?? "component";
  const server = serve({
    [COMPONENT_RELS]: { component: "x", hidden_downstreams: 0, hidden_upstreams: 0, ...(opts.rels ?? { relationships: [] }) },
    [SYSTEM_RELS]: { system: "x", hidden: 0, ...(opts.systemRels ?? { relationships: [] }) },
    [UNMATCHED]: opts.unmatched ?? inbox(),
    "/systems": { systems: opts.systems ?? systems },
    "/locations": { locations: opts.locations ?? [] },
    "/components": { components: opts.components ?? components },
    "/auth/me": admin,
    "/relationship-types": { relationship_types: CATALOG_LIST },
    "/approvals": { items: opts.proposals ?? [], hidden: 0, waiting: (opts.proposals ?? []).length, more: false },
    "/components/{name}/reachability": {
      component: "x",
      endpoints: opts.holdBy !== undefined ? [{ endpoint: "tcp", gate_reasons: [{ kind: "upstream", source: opts.holdBy, since: new Date().toISOString(), component: "pdu-1" }] }] : [],
    },
    "/views/fleet": fleet,
    // The side panel's reads: nothing reported unless a test says otherwise.
    "/components/{name}/reported/values": { component: "x", values: [], total: 0, hidden: 0 },
    "/components/{name}/reported/events": { component: "x", events: [], more: false, hidden: 0 },
    "/components/{name}/reported/logs": { component: "x", logs: [], more: false, hidden: 0 },
    ...opts.routes,
  });
  const result = render(() => (
    <RelationshipsPanel kind={kind} id={opts.id ?? (kind === "system" ? uuidFor("boardroom-a") : PLATFORM)} canUpdate={opts.canUpdate ?? true} canDecide={opts.canDecide} />
  ));
  if (opts.settle ?? true) await server.settle();
  return { ...result, server };
}

type Mounted = Awaited<ReturnType<typeof mount>>;
const row = (q: Mounted, r: Relationship) => q.getByTestId(`relationship-${r.id}`);
const flat = (el: Element) => el.textContent!.replace(/\s+/g, " ").trim();
const badges = (el: Element) => [...el.querySelectorAll("[data-testid=relationship-badge]")].map(flat);
// The Unmatched tab is drawn only when there are unmatched records, and is a
// tab to open, as Systems and Components are.
const showUnmatched = async (q: { queryByRole: (r: string, o: object) => HTMLElement | null }) => {
  const tab = q.queryByRole("tab", { name: /^Unmatched/ });
  if (tab) fireEvent.click(tab);
  await waitFor(() => expect(document.querySelector("[data-testid=unmatched-records]")).toBeTruthy());
};
const things = (q: { getByTestId: (id: string) => HTMLElement }) => [...q.getByTestId("relationships").querySelectorAll("tbody tr")];
// A row opens its side panel: by its button here, and by the whole row in the
// tests of the click itself. The panel is portaled, so it is read from screen.
const openPanel = async (q: Mounted, r: Relationship) => {
  fireEvent.click(within(row(q, r)).getByRole("button", { name: /: what it reports$/ }));
  return await screen.findByTestId("related-panel");
};

describe("RelationshipsPanel", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  // The card (#3739): one card, tabs for Systems, Components and Unmatched, a
  // table of one row per thing with a badge for each relationship it has.
  describe("the card", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const codecObserved = rel("dev-42", { downstream_label: "Codec 1" });
    const codecManaged = managed("dev-42", { downstream_label: "Codec 1" });

    it("is one row per thing with one badge per relationship, and a row never starts with a verb", async () => {
      const q = await mount({ rels: { relationships: [codecObserved, codecManaged, boardroom] } });
      const rows = [...q.getByTestId("relationships").querySelectorAll("tbody tr")];
      expect(rows).toHaveLength(1); // the Systems tab; the Components tab is the other
      expect(flat(rows[0]!)).toMatch(/^Boardroom A/);
      expect(badges(rows[0]!)).toEqual(["observes"]);
      fireEvent.click(q.getByRole("tab", { name: /^Components/ }));
      const codec = row(q, codecObserved);
      expect(flat(codec)).toMatch(/^Codec 1/);
      expect(badges(codec)).toEqual(["observes", "manages"]);
    });

    it("words the badges from this page's side, as the API does", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [codecObserved, codecManaged] } });
      expect(badges(row(q, codecObserved))).toEqual(["observed by", "managed by"]);
    });

    it("has tabs with their counts, draws a tab only when it has rows, and no bar for one kind", async () => {
      const both = await mount({ rels: { relationships: [codecObserved, codecManaged, boardroom] } });
      expect(both.getByRole("tab", { name: "Systems (1)" })).toBeTruthy();
      expect(both.getByRole("tab", { name: "Components (1)" })).toBeTruthy();
      expect(both.queryByRole("tab", { name: /^Unmatched/ })).toBeNull();
      cleanup();
      const one = await mount({ rels: { relationships: [boardroom] } });
      expect(one.queryByRole("tablist")).toBeNull();
      expect(flat(one.getByTestId("relationships").querySelector("tbody")!)).toContain("Boardroom A");
    });

    it("has an Unmatched tab only when there are unmatched records, with their count", async () => {
      const none = await mount({ rels: { relationships: [boardroom, codecObserved] } });
      expect(none.queryByRole("tab", { name: /^Unmatched/ })).toBeNull();
      cleanup();
      const some = await mount({ rels: { relationships: [boardroom, codecObserved] }, unmatched: inbox(annex) });
      expect(some.getByRole("tab", { name: "Unmatched (1)" })).toBeTruthy();
      fireEvent.click(some.getByRole("tab", { name: /^Unmatched/ }));
      expect(await some.findByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
    });

    it("has no count line above the tables", async () => {
      const q = await mount({ rels: { relationships: [boardroom] }, unmatched: inbox(annex) });
      expect(q.container.textContent).not.toMatch(/\d+ observed|\d+ unmatched/);
    });

    it("has a search over name, label, place and the ID, and over the unmatched ID", async () => {
      const room = { id: uuidFor("hq"), name: "hq", label: "Hq Tower" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "annex" ? { ...s, location_id: room.id } : s));
      const many = Array.from({ length: 12 }, (_, i) => onSystem(`zr-m-${i}`, `m-${i}`, `Meeting ${i}`));
      const annexRel = onSystem("zr-annex-1", "annex", "Annex");
      const q = await mount({ rels: { relationships: [boardroom, annexRel, ...many] }, systems: placed, locations: [room], unmatched: inbox(annex) });
      const search = q.getByRole("searchbox", { name: "Search relationships" });
      const names = () => [...q.getByTestId("relationships").querySelectorAll("tbody tr")].map((r) => flat(r));
      fireEvent.input(search, { target: { value: "hq tower" } });
      expect(names()).toHaveLength(1);
      expect(names()[0]).toMatch(/^Annex/);
      fireEvent.input(search, { target: { value: "zr-boardroom-a" } });
      expect(names()[0]).toMatch(/^Boardroom A/);
      fireEvent.input(search, { target: { value: "ucc-room-id" } });
      fireEvent.click(q.getByRole("tab", { name: /^Unmatched/ }));
      expect(await q.findByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
      fireEvent.input(search, { target: { value: "nothing like it" } });
      expect(q.getByTestId("relationships").textContent).toContain("No unmatched ID matches.");
    });

    it("tells two things with one label apart by their full paths, root first", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const sites = ["Hq", "Regional 01"].map((label) => ({ id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label, parent_id: campus.id }) as unknown as Location);
      const huddles = sites.map((site) => ({ ...systems[0]!, id: uuidFor(`h-${site.name}`), name: `h-${site.name}`, label: "Huddle 1", location_id: site.id }));
      const bars: Comp[] = huddles.map((s) => ({ id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update"] }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], components: [...components, ...bars], locations: [campus, ...sites] });
      expect(flat(row(q, rels[0]!))).toContain("Campus / Hq / Huddle 1");
      expect(flat(row(q, rels[1]!))).toContain("Campus / Regional 01 / Huddle 1");
      expect(flat(row(q, rels[0]!))).not.toMatch(/bar-h-/);
    });

    it("says the whole path of a system, searches any step of it, and sorts on it", async () => {
      const campus = { id: uuidFor("campus"), name: "campus", label: "Campus" } as unknown as Location;
      const tower = { id: uuidFor("tower"), name: "tower", label: "Tower", parent_id: campus.id } as unknown as Location;
      const annex = { id: uuidFor("annex-site"), name: "annex-site", label: "Annex Site", parent_id: campus.id } as unknown as Location;
      const placed = systems.map((s) => ({ ...s, location_id: s.name === "annex" ? annex.id : tower.id }));
      const many = Array.from({ length: 12 }, (_, i) => onSystem(`zr-m-${i}`, `m-${i}`, `Meeting ${i}`));
      const q = await mount({ rels: { relationships: [boardroom, onSystem("zr-annex-1", "annex", "Annex"), ...many] }, systems: placed, locations: [campus, tower, annex] });
      expect(flat(row(q, boardroom))).toContain("Campus / Tower");
      // Any step of the path is found.
      fireEvent.input(q.getByRole("searchbox", { name: "Search relationships" }), { target: { value: "campus" } });
      expect(things(q).map(flat).join(" ")).toContain("Boardroom A");
      fireEvent.input(q.getByRole("searchbox", { name: "Search relationships" }), { target: { value: "annex site" } });
      expect(things(q)).toHaveLength(1);
      fireEvent.input(q.getByRole("searchbox", { name: "Search relationships" }), { target: { value: "" } });
      // The column sorts by the whole path: "Campus / Annex Site" before "Campus / Tower".
      fireEvent.click(q.getByRole("button", { name: "Where" }));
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

    it("has a port column when a row has a port, sortable, and none otherwise", async () => {
      const port = managed("3", { key: undefined, value: undefined, upstream_instance: "3", downstream_label: "Codec 1" });
      const q = await mount({ id: CODEC, rels: { relationships: [port] } });
      expect(q.getByRole("columnheader", { name: "Port" })).toBeTruthy();
      expect(flat(row(q, port))).toContain("3");
      cleanup();
      const plain = await mount({ id: CODEC, rels: { relationships: [codecObserved] } });
      expect(plain.queryByRole("columnheader", { name: "Port" })).toBeNull();
    });

    it("has no End or Manage on a row: they are in the side panel, at its foot", async () => {
      const panelObs = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const q = await mount({ rels: { relationships: [panelObs] } });
      expect(q.queryByRole("button", { name: /^(End|Manage)/ })).toBeNull();
      const panel = await openPanel(q, panelObs);
      const rail = screen.getByRole("dialog").querySelector("footer")!;
      expect(rail).toBeTruthy();
      expect(within(rail as HTMLElement).getByRole("button", { name: /^End/ })).toBeTruthy();
      expect(within(rail as HTMLElement).getByRole("button", { name: "Manage Panel 1" })).toBeTruthy();
      expect(within(panel).queryByRole("button", { name: /^(End|Manage)/ })).toBeNull();
    });

    it("gives a viewer's panel no End, no Manage and no empty rail", async () => {
      const q = await mount({ canUpdate: false, rels: { relationships: [rel("dev-42", { downstream_label: "Codec 1" })] } });
      await openPanel(q, codecObserved);
      expect(screen.queryByRole("button", { name: /^(End|Manage)/ })).toBeNull();
      expect(screen.getByRole("dialog").querySelector("footer")).toBeNull();
    });
  });

  describe("on a codec", () => {
    const observed = rel("dev-42", { last_reported_at: ago(120) });
    const manages = managed("dev-42");

    it("reads each fact as its own sentence, observed and managed", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [manages, observed] } });
      // One row for the one thing, in the catalog's words joined.
      expect(things(q)).toHaveLength(1);
      expect(badges(row(q, observed))).toEqual(["observed by", "managed by"]);
      // The name is not a second target: the link to its page is in the panel.
      expect(within(row(q, observed)).queryByRole("link")).toBeNull();
      const panel = await openPanel(q, observed);
      expect(within(panel).getByTestId("related-line").textContent).toBe("Observed and managed by UCC Platform");
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${CODEC}`);
    });

    it("keeps the ID the service uses off the line, and shows it in the panel", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      expect(flat(row(q, observed))).not.toContain("dev-42");
      expect(q.getByTestId("relationships").textContent).not.toMatch(/record/i);
      const panel = await openPanel(q, observed);
      expect(within(panel).getByTestId(`related-rel-${observed.id}`).textContent).toContain("ID in UCC Platform: dev-42");
      expect(panel.textContent).not.toMatch(/record/i);
    });

    it("shows an ID the relationships share once, without the verbs the top line already says", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed, manages] } });
      const panel = await openPanel(q, observed);
      const section = within(panel).getByTestId("related-relationships");
      expect(section.textContent!.match(/dev-42/g)).toHaveLength(1);
      expect(flat(section)).toContain("ID in UCC Platform: dev-42");
      expect(section.textContent).not.toMatch(/Observed by|Managed by/);
      expect(within(panel).getByTestId("related-line").textContent).toBe("Observed and managed by UCC Platform");
    });

    it("keeps separate lines, each with its verbs, when the IDs differ", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id", upstream_instance: "zr-9" });
      const q = await mount({ id: CODEC, rels: { relationships: [observed, manages, byRoom] } });
      const section = within(await openPanel(q, observed)).getByTestId("related-relationships");
      const lines = [...section.querySelectorAll("li")].map(flat);
      expect(lines).toHaveLength(2);
      expect(lines.find((l) => l.includes("dev-42"))).toMatch(/observed and managed by/i);
      expect(lines.find((l) => l.includes("zr-9"))).toMatch(/observed by/i);
    });

    it("says nothing about time on a row that is fresh, nor in its panel", async () => {
      const live = rel("dev-42", { last_reported_at: ago(7), presence: "live" });
      const q = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(badges(row(q, live))).toEqual(["observed by"]);
      expect(within(row(q, live)).queryByTestId("freshness")).toBeNull();
      const panel = await openPanel(q, live);
      expect(within(panel).queryByTestId("freshness")).toBeNull();
      expect(panel.textContent).not.toMatch(/7s|last reported/i);
    });

    it("wears the worst of the relationships it holds", async () => {
      const gone = rel("dev-42", { last_reported_at: ago(900), presence: "missing", missing_since: ago(300) });
      const fine = managed("dev-42", { presence: "live" });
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

    it("marks a row late when its service has gone quiet, and says so", async () => {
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

    it("says once on the service's own page that it has gone quiet, not on every row", async () => {
      const a = rel("dev-42", { last_reported_at: ago(300), presence: "unknown" });
      const b = onSystem("R-1", "annex", "Annex", { last_reported_at: ago(240), presence: "unknown" });
      const q = await mount({ rels: { relationships: [a, b] } });
      const panel = within(q.getByTestId("relationships"));
      expect(panel.getAllByTestId("freshness")).toHaveLength(1);
      expect(panel.getByTestId("service-quiet").textContent).toContain("This service has gone quiet");
      expect(panel.getByTestId("freshness").textContent).toBe("4m");
      cleanup();
      const ok = await mount({ rels: { relationships: [rel("dev-42", { last_reported_at: ago(7), presence: "live" })] } });
      expect(ok.queryByTestId("service-quiet")).toBeNull();
    });

    it("says nothing on a managed row that is live, and the same words for the others", async () => {
      const live = managed("dev-42", { presence: "live" });
      const q = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(flat(row(q, live))).not.toMatch(/reported|missing|heard/);
      cleanup();
      const gone = managed("dev-42", { presence: "missing" });
      const m = await mount({ id: CODEC, rels: { relationships: [gone] } });
      expect(within(row(m, gone)).getByText("missing").className).toContain("text-warning");
      cleanup();
      const never = managed("dev-42", { presence: "never_reported" });
      const n = await mount({ id: CODEC, rels: { relationships: [never] } });
      expect(flat(row(n, never))).toContain("not reported yet");
    });

    it("says which port a management relationship is on", async () => {
      const port = managed("3", { key: undefined, value: undefined, upstream_instance: "3" });
      const q = await mount({ id: CODEC, rels: { relationships: [port] } });
      expect(flat(row(q, port))).toContain("UCC Platform");
      expect(within(row(q, port)).getByText("3", { selector: "td span" })).toBeTruthy();
      expect(badges(row(q, port))).toEqual(["managed by"]);
    });

    it("asks for every type at once, not one", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      for (const call of q.server.callsTo("GET", `/components/${CODEC}/relationships`)) expect(call.query).toBe("");
    });

    it("counts a service it cannot see, on either end, and names none", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed], hidden_upstreams: 2, hidden_downstreams: 1 } });
      expect(q.container.textContent).toContain("and 3 more you cannot see");
    });

    it("shows the count alone when every relationship is hidden", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [], hidden_upstreams: 1 } });
      expect(q.container.textContent).toContain("and 1 more you cannot see");
      expect(q.container.textContent).not.toContain("observed");
    });

    it("joins a relationship of any other type to its thing's row, with the outlet it is on", async () => {
      const power = rel("x", { type: "power", key: undefined, value: undefined, upstream_verb: "powers", downstream_verb: "powered by", upstream_instance: "3", upstream_row: "outlet" });
      const q = await mount({ id: CODEC, rels: { relationships: [observed, power] } });
      expect(things(q)).toHaveLength(1);
      expect(badges(row(q, power))).toEqual(["powered by", "observed by"]);
      expect(q.getByRole("columnheader", { name: "Outlet" })).toBeTruthy();
    });

    it("ends the one that is not the fact it names, after a confirm, and the other stays", async () => {
      const asked = answerConfirms(true);
      let del: string | undefined;
      const q = await mount({
        id: CODEC,
        rels: { relationships: [observed, manages] },
        routes: {
          [END]: (req: Req) => {
            del = req.path;
            return reply(null, 204);
          },
          [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: del ? [observed] : [observed, manages] }),
        },
      });
      // End is not on the row: it is in the panel, beside the relationship it ends.
      expect(q.queryByRole("button", { name: /^End/ })).toBeNull();
      await openPanel(q, observed);
      fireEvent.click(screen.getByRole("button", { name: "End: Managed by UCC Platform" }));
      await waitFor(() => expect(del).toBe(`/relationships/${manages.id}`));
      expect(asked.mock.calls[0]![0]).toContain('End "Managed by UCC Platform"?');
      expect(asked.mock.calls[0]![0]).toContain("Commands can no longer be sent through it");
      await waitFor(() => expect(badges(row(q, observed))).toEqual(["observed by"]));
      expect(screen.getByTestId(`related-rel-${observed.id}`)).toBeTruthy();
    });

    it("offers no Manage button on a codec's own page", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      expect(q.queryByRole("button", { name: /^Manage/ })).toBeNull();
    });
  });

  describe("on a system", () => {
    const SYS = uuidFor("boardroom-a");
    const obs = onSystem("R-415A", "boardroom-a", undefined, { last_reported_at: ago(120) });

    it("reads Observed by the service on the record", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [obs], hidden: 1 } });
      expect(flat(row(q, obs))).toMatch(/^ucc-platform/);
      expect(badges(row(q, obs))).toEqual(["observed by"]);
      expect(q.container.textContent).toContain("and 1 more you cannot see");
      // The service is a link in the panel, beside the thing this page is.
      await openPanel(q, obs);
      expect(screen.getByTestId("related-service").getAttribute("href")).toBe(`/components/${PLATFORM}`);
    });

    it("names the service by its label when it has one", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [{ ...obs, upstream_label: "Meeting Platform" }] } });
      expect(flat(row(q, obs))).toMatch(/^Meeting Platform/);
    });

    it("never asks for a service's unmatched records", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [obs] } });
      expect(q.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
    });

    it("can end an observation when the caller may update the system and the service", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [obs] } });
      await openPanel(q, obs);
      expect(screen.getByRole("button", { name: "End: Observed by ucc-platform" })).toBeTruthy();
    });
  });

  describe("on a service", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const annexRel = onSystem("zr-annex-1", "annex", "Annex");
    const bound: Body = { relationships: [boardroom, onSystem("zr-huddle-north", "huddle-north", "Huddle North")], hidden_downstreams: 2 };

    it("lists each record with what it lands on, a badge each, and counts on the tabs", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      expect(flat(row(q, boardroom))).toMatch(/^Boardroom A/);
      expect(badges(row(q, boardroom))).toEqual(["observes"]);
      expect(q.getByRole("tab", { name: "Systems (2)" })).toBeTruthy();
      expect(q.getByRole("tab", { name: "Unmatched (1)" })).toBeTruthy();
      expect(q.container.textContent).toContain("and 2 more you cannot see");
      await openPanel(q, boardroom);
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}`);
    });

    it("lists systems and components in a tab each, with how many, one not mixed into the other", async () => {
      const codec = rel("dev-42", { downstream_label: "Codec 1" });
      const q = await mount({ rels: { relationships: [codec, onSystem("zr-huddle-north", "huddle-north", "Huddle North"), managed("dev-42", { downstream_label: "Codec 1" }), boardroom] } });
      const lines = () => things(q).map(flat);
      expect(lines()).toEqual([expect.stringMatching(/^Boardroom A/), expect.stringMatching(/^Huddle North/)]);
      // Observed and managed are one row about one component, and one is counted.
      fireEvent.click(q.getByRole("tab", { name: "Components (1)" }));
      await waitFor(() => expect(lines()).toEqual([expect.stringMatching(/^Codec 1/)]));
      expect(badges(things(q)[0]!)).toEqual(["observes", "manages"]);
      expect(q.getByRole("tab", { name: "Systems (2)" })).toBeTruthy();
    });

    it("lists components that share a label in the order of the systems they are in", async () => {
      const huddles = ["Huddle 2", "Huddle 10", "Huddle 1"].map((label) => ({ ...systems[0]!, id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update"],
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
      expect(within(line as HTMLElement).getByText("Hq Tower 12 01")).toBeTruthy();
    });

    it("tells components that share a label apart by the system each is in, on a row, in the picker and in the search", async () => {
      const bars: Comp[] = ["boardroom-a", "annex"].map((system) => ({
        id: uuidFor(`bar-${system}`), name: `bar-${system}`, label: "Conferencing Bar", system, system_id: uuidFor(system), system_count: 1, actions: ["update"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const many = Array.from({ length: 12 }, (_, i) => rel(`other-${i}`, { downstream_label: "Wall Plate" }));
      const q = await mount({ rels: { relationships: [...rels, ...many] }, unmatched: inbox(annex), components: [...components, ...bars] });
      expect(flat(row(q, rels[0]!))).toContain("Boardroom A");
      expect(flat(row(q, rels[1]!))).toContain("Annex");
      await showUnmatched(q);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      const options = [...q.getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("Conferencing Bar · Annex");
      expect(options).toContain("Conferencing Bar · Boardroom A");
      fireEvent.input(q.getByRole("searchbox"), { target: { value: "boardroom" } });
      fireEvent.click(q.getByRole("tab", { name: /^Components/ }));
      expect(q.queryByTestId(`relationship-${rels[1]!.id}`)).toBeNull();
      expect(row(q, rels[0]!)).toBeTruthy();
    });

    it("adds the name in the picker where a label and its system both repeat, as two sites' Huddle 1 do", async () => {
      const huddles = ["hq", "regional"].map((site) => ({ ...systems[0]!, id: uuidFor(`${site}-huddle`), name: `${site}-huddle`, label: "Huddle 1" }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update"],
      }));
      const q = await mount({ unmatched: inbox(annex), systems: [...systems, ...huddles], components: [...components, ...bars] });
      await showUnmatched(q);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      const options = [...q.getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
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
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${uuidFor("panel-1")}`);
    });

    it("shows an unmatched record with its count, last heard and the keys it carried, and no empty Unmatched when there are none", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      await showUnmatched(q);
      const unmatched = q.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect(flat(unmatched)).toContain("heard 12 times");
      expect(flat(unmatched)).toContain("last 40s ago");
      expect(within(unmatched).getByText("participant-count")).toBeTruthy();
      cleanup();
      const wide = await mount({ rels: bound, unmatched: inbox({ ...annex, keys_carried: ["a", "b", "c", "d", "e", "f"] }) });
      await showUnmatched(wide);
      const row = wide.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect(within(row).getByText("d")).toBeTruthy();
      expect(within(row).queryByText("e")).toBeNull();
      expect(within(row).getByText("+2 more")).toBeTruthy();
      cleanup();
      const none = await mount({ rels: bound, unmatched: inbox() });
      expect(none.queryByTestId("unmatched-records")).toBeNull();
      expect(none.container.textContent).not.toContain("Unmatched");
    });

    it("shows a service whose records are all unmatched", async () => {
      const q = await mount({ unmatched: inbox(annex) });
      expect(q.queryByRole("tab")).toBeNull();
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
    });

    it("relates an unmatched record in place, and the row moves up to an Observes sentence", async () => {
      let made: Req | undefined;
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: {
          [MAKE]: (req: Req) => {
            made = req;
            return annexRel;
          },
          [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 2, hidden_upstreams: 0, relationships: made ? [...bound.relationships, annexRel] : bound.relationships }),
          [UNMATCHED]: () => (made ? inbox() : inbox(annex)),
        },
      });
      await showUnmatched(q);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      const picker = q.getByLabelText("What zr-annex-1 is about") as HTMLSelectElement;
      // Only what the caller may update, never the service itself.
      const values = Array.from(picker.options).map((o) => o.value);
      expect(values).toContain(`system:${uuidFor("annex")}`);
      expect(values).toContain(`component:${uuidFor("panel-1")}`);
      expect(values).not.toContain(`component:${PLATFORM}`);
      fireEvent.change(picker, { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));
      await waitFor(() => expect(made).toBeTruthy());
      expect(made!.body).toEqual({ type: "observation", upstream: PLATFORM, key: "ucc-room-id", value: "zr-annex-1", downstream_kind: "system", downstream: uuidFor("annex") });
      await waitFor(() => expect(flat(row(q, annexRel))).toContain("Annex"));
      expect(badges(row(q, annexRel))).toEqual(["observes"]);
      expect(q.queryByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeNull();
    });

    it("shows a refusal in plain words and keeps the row where it was", async () => {
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: { [MAKE]: () => reply({ status: 403, title: "Forbidden", detail: "Ask for system:update over the system." }, 403) },
      });
      await showUnmatched(q);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      fireEvent.change(q.getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));
      expect((await q.findByRole("alert")).textContent).toContain("Not allowed: Ask for system:update over the system.");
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
      await showUnmatched(q);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      fireEvent.change(q.getByLabelText("What zr-annex-1 is about"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));
      expect((await q.findByRole("alert")).textContent).toContain("Not found: it is gone, or outside what you can see.");
      await waitFor(() => expect(q.server.callsTo("GET", "/systems").length).toBe(2));
    });

    it("ends an observation after a confirm, and the record reads as unmatched again", async () => {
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
          [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 2, hidden_upstreams: 0, relationships: del ? [bound.relationships[1]] : bound.relationships }),
          [UNMATCHED]: () => (del ? inbox(annex, { ...annex, value: "zr-boardroom-a", count: 1 }) : inbox(annex)),
        },
      });
      await openPanel(q, boardroom);
      fireEvent.click(screen.getByRole("button", { name: "End: Observes Boardroom A" }));
      expect(asked).toHaveBeenCalled();
      expect(asked.mock.calls[0]![0]).toContain("from Unmatched on ucc-platform's page");
      await waitFor(() => expect(del).toBe(`/relationships/${boardroom.id}`));
      await waitFor(() => expect(q.queryByRole("tab", { name: /^Unmatched/ })).toBeTruthy());
      await showUnmatched(q);
      await waitFor(() => expect(q.getByTestId("unmatched-ucc-room-id-zr-boardroom-a")).toBeTruthy());
      expect(q.queryByTestId(`relationship-${boardroom.id}`)).toBeNull();
    });

    it("does nothing when the end is not confirmed", async () => {
      answerConfirms(false);
      const q = await mount({ rels: bound });
      await openPanel(q, boardroom);
      await q.server.settle();
      const reads = q.server.calls.length;
      fireEvent.click(screen.getByRole("button", { name: "End: Observes Boardroom A" }));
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
      fireEvent.click(screen.getByRole("button", { name: "End: Observes Boardroom A" }));
      expect((await screen.findByRole("alert")).textContent).toContain("This relationship is already gone, or its other end is outside what you can see.");
      await waitFor(() => expect(q.server.callsTo("GET", `/components/${PLATFORM}/relationships`).length).toBe(2));
    });

    it("offers no end on a relationship whose other end the caller cannot update, or cannot see listed", async () => {
      const q = await mount({
        rels: { relationships: [onSystem("zr-boardroom-a", "boardroom-a"), onSystem("zr-x", "elsewhere")] },
        systems: [{ ...systems[0]!, actions: ["read"] }, systems[1]!],
      });
      expect(q.queryByRole("button", { name: /^End/ })).toBeNull();
    });

    describe("making a management relationship", () => {
      const panelObs = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });
      const panelMgd = managed("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1"), downstream_label: "Panel 1" });

      it("makes one from an observed component row, and the Managed row appears beside it", async () => {
        let made: Req | undefined;
        const q = await mount({
          rels: { relationships: [panelObs] },
          routes: {
            [MAKE]: (req: Req) => {
              made = req;
              return panelMgd;
            },
            [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: made ? [panelObs, panelMgd] : [panelObs] }),
          },
        });
        expect(q.queryByRole("button", { name: /^Manage/ })).toBeNull();
        await openPanel(q, panelObs);
        fireEvent.click(screen.getByRole("button", { name: "Manage Panel 1" }));
        await waitFor(() => expect(made).toBeTruthy());
        expect(made!.body).toEqual({ type: "management", upstream: PLATFORM, key: "ucc-device-id", value: "dev-42", downstream_kind: "component", downstream: uuidFor("panel-1") });
        // One thing, observed and managed now: one row, and no second Manage button.
        await waitFor(() => expect(badges(row(q, panelObs))).toEqual(["observes", "manages"]));
        expect(screen.queryByRole("button", { name: /^Manage/ })).toBeNull();
      });

      it("shows the server's refusal on the panel", async () => {
        const q = await mount({
          rels: { relationships: [panelObs] },
          routes: { [MAKE]: () => reply({ status: 409, title: "Conflict", detail: "something is already managed under this ID" }, 409) },
        });
        await openPanel(q, panelObs);
        fireEvent.click(screen.getByRole("button", { name: "Manage Panel 1" }));
        expect((await screen.findByRole("alert")).textContent).toContain("Panel 1: something is already managed under this ID");
      });

      it("offers none beside a system, which takes no command, nor to a caller who may not update the component", async () => {
        const sys = await mount({ rels: { relationships: [onSystem("zr-boardroom-a", "boardroom-a")] } });
        expect(sys.queryByRole("button", { name: /^Manage/ })).toBeNull();
        cleanup();
        const ro = await mount({
          rels: { relationships: [panelObs] },
          routes: { "/components": { components: components.map((c) => (c.name === "panel-1" ? { ...c, actions: ["read"] } : c)) } },
        });
        expect(ro.queryByRole("button", { name: /^Manage/ })).toBeNull();
      });
    });

    describe("a service with many records", () => {
      const many = Array.from({ length: 60 }, (_, i) => onSystem(`zr-room-${String(i + 1).padStart(3, "0")}`, `room-${i + 1}`, `Room ${i + 1}`));
      const lost = Array.from({ length: 40 }, (_, i) => ({ ...annex, value: `zr-lost-${String(i + 1).padStart(3, "0")}` }));
      const manySystems: System[] = many.map((r) => ({ id: r.downstream_id, name: r.downstream, label: r.downstream_label, member_count: 1, actions: ["update"] }));

      it("shows the first 25 of each tab, then more on request, and counts them all on the tabs", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        expect(things(q)).toHaveLength(25);
        expect(q.getByRole("tab", { name: "Systems (60)" })).toBeTruthy();
        expect(q.getByRole("tab", { name: "Unmatched (40)" })).toBeTruthy();
        fireEvent.click(q.getByRole("button", { name: "Show 25 more of 35" }));
        expect(things(q)).toHaveLength(50);
        fireEvent.click(q.getByRole("button", { name: "Show 10 more" }));
        expect(things(q)).toHaveLength(60);
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
        await showUnmatched(q);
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
        // The search covers both: the count on a tab is what it keeps.
        fireEvent.input(q.getByLabelText("Search relationships"), { target: { value: "codec 1" } });
        expect(q.getByRole("tab", { name: "Systems (0)" })).toBeTruthy();
        expect(q.getByRole("tab", { name: "Components (10)" })).toBeTruthy();
      });

      it("searches the record or the name, and says when nothing matches", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        const search = q.getByLabelText("Search relationships") as HTMLInputElement;
        fireEvent.input(search, { target: { value: "zr-room-060" } });
        expect(things(q)).toHaveLength(1);
        fireEvent.input(search, { target: { value: "room 7" } });
        expect(things(q).map(flat)[0]).toMatch(/^Room 7/);
        fireEvent.input(search, { target: { value: "no such thing" } });
        expect(q.container.textContent).toContain("No relationship matches.");
      });

      it("takes no search when the lists are short", async () => {
        const q = await mount({ rels: { relationships: many.slice(0, 5) }, unmatched: inbox(annex), systems: manySystems });
        expect(q.queryByLabelText("Search relationships")).toBeNull();
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
      });
    });

    it("ties the Relate button to its picker by an id that survives a value with spaces", async () => {
      const q = await mount({ unmatched: inbox({ ...annex, value: "zr room 1" }) });
      await showUnmatched(q);
      const trigger = q.getByRole("button", { name: "Relate zr room 1" });
      fireEvent.click(trigger);
      const controls = trigger.getAttribute("aria-controls")!;
      expect(controls).not.toMatch(/\s/);
      expect(document.getElementById(controls)).toBe(q.getByTestId("relate-row-zr room 1"));
    });

    // Both reads keep polling whichever answers first: the poll decision is
    // one reactive fact over both reads, so the read that landed while the
    // other was still out learns when the other lands.
    const pollsBoth = async (first: "relationships" | "unmatched", b: Body, u: UnmatchedRecords) => {
      vi.useFakeTimers();
      const hits = { relationships: 0, unmatched: 0 };
      let releaseSecond: (() => void) | undefined;
      const second = new Promise<void>((r) => (releaseSecond = r));
      const read = (which: "relationships" | "unmatched", body: unknown) => async () => {
        hits[which]++;
        if (which !== first && hits[which] === 1) await second;
        return body;
      };
      await mount({ settle: false, routes: { [COMPONENT_RELS]: read("relationships", { component: "x", hidden_upstreams: 0, hidden_downstreams: 0, ...b }), [UNMATCHED]: read("unmatched", u) } });
      await vi.advanceTimersByTimeAsync(50);
      releaseSecond!();
      await vi.advanceTimersByTimeAsync(50);
      expect(hits).toEqual({ relationships: 1, unmatched: 1 });
      await vi.advanceTimersByTimeAsync(5_100);
      expect(hits.relationships).toBeGreaterThanOrEqual(2);
      expect(hits.unmatched).toBeGreaterThanOrEqual(2);
    };
    it("keeps polling the unmatched records when they answered before the relationships did", () => pollsBoth("unmatched", { relationships: [] }, inbox(annex)));
    it("keeps polling the relationships when they answered before the unmatched records did", () => pollsBoth("relationships", bound, inbox()));
  });

  describe("the side panel", () => {
    const observed = rel("dev-42", { last_reported_at: ago(120) });
    const manages = managed("dev-42");
    const REPORTED = (read: string, id: string) => `/components/${id}/reported/${read}`;
    const reportedBody = {
      "/components/{name}/reported/values": {
        component: "x",
        values: [{ kind: "metric", key: "participant-count", label: "Participants", value: 7, unit: "people", ts: ago(30), observed_at: ago(30), owner_kind: "component", owner: "codec-1", owner_id: CODEC }],
        total: 1,
        hidden: 0,
      },
      "/components/{name}/reported/events": { component: "x", events: [{ key: "call-started", message: "Weekly sync", ts: ago(60), owner_kind: "component", owner: "codec-1", owner_id: CODEC }], more: false, hidden: 0 },
      "/components/{name}/reported/logs": { component: "x", logs: [{ message: "codec rebooted", ts: ago(50), owner_kind: "component", owner: "codec-1", owner_id: CODEC }], more: false, hidden: 0 },
    };

    it("opens from anywhere on the row, and puts itself in the address so Back closes it", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      const li = row(q, observed);
      expect(within(li).getByRole("button", { name: /: what it reports$/ }).tagName).toBe("BUTTON");
      fireEvent.click(li);
      expect(await screen.findByTestId("related-panel")).toBeTruthy();
      expect(window.location.search).toContain(`related=${encodeURIComponent(`downstream:component:${PLATFORM}`)}`);
    });

    it("reads what the service reported on this one thing, from the thing's page", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed, manages] }, routes: reportedBody });
      const panel = await openPanel(q, observed);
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

    it("reads the same from the service's page, the service being this page", async () => {
      const q = await mount({ rels: { relationships: [observed, manages] }, routes: reportedBody });
      const panel = await openPanel(q, observed);
      await q.server.settle();
      const calls = q.server.callsTo("GET", REPORTED("values", PLATFORM));
      expect(calls[0]!.query).toContain(`owner=${CODEC}`);
      expect(within(panel).getByTestId("related-line").textContent).toBe("Observed and managed by UCC Platform");
    });

    it("titles the panel the same from both ends, the thing with its address", async () => {
      const inSystem = components.map((c) => (c.id === CODEC ? { ...c, system_id: uuidFor("boardroom-a") } : c));
      const fromThing = await mount({ id: CODEC, rels: { relationships: [observed] }, components: inSystem });
      await openPanel(fromThing, observed);
      const a = flat(screen.getByRole("dialog"));
      expect(a).toContain("codec-1");
      expect(a).toContain("Boardroom A");
      fromThing.unmount();
      cleanup();
      window.history.replaceState(null, "", "/");
      const fromService = await mount({ rels: { relationships: [observed] }, components: inSystem });
      await openPanel(fromService, observed);
      const b = flat(screen.getByRole("dialog"));
      expect(b).toContain("Boardroom A");
      expect(b.indexOf("Codec 1")).toBe(a.indexOf("Codec 1"));
    });

    it("draws values a service reports per row as one line per key with its rows folded, and says Last observed", async () => {
      const peripherals = ["dev-1", "dev-2", "dev-3", "dev-4", "dev-5"].map((instance) => ({
        kind: "property", key: "peripheral-kind", label: "Peripheral Kind", instance, value: "camera", ts: ago(30), observed_at: ago(7), owner_kind: "component", owner: "codec-1", owner_id: CODEC,
      }));
      const routes = { ...reportedBody, "/components/{name}/reported/values": { component: "x", values: [...peripherals, ...reportedBody["/components/{name}/reported/values"].values], total: 6, hidden: 0 } };
      const q = await mount({ id: CODEC, rels: { relationships: [observed] }, routes });
      const panel = await openPanel(q, observed);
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
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      const panel = await openPanel(q, observed);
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
        const q = await mount({ id: CODEC, rels: { relationships: [observed] }, routes: { [VALUES]: boom } });
        const panel = await openPanel(q, observed);
        const alert = await within(panel).findByRole("alert");
        expect(alert.textContent).toContain("the read broke");
        expect(within(alert).getByRole("button", { name: "Retry" })).toBeTruthy();
        expect(within(panel).queryByTestId("related-nothing")).toBeNull();
        expect(within(panel).queryByText("You may not view what this service reports.")).toBeNull();
      });

      it("does not call a server error on every read a permission refusal, and Retry reads again and recovers", async () => {
        let fail = true;
        const read = (ok: unknown) => () => (fail ? boom() : ok);
        const q = await mount({
          id: CODEC,
          rels: { relationships: [observed] },
          routes: {
            [VALUES]: read(reportedBody[VALUES]),
            [EVENTS]: read(reportedBody[EVENTS]),
            [LOGS]: read(reportedBody[LOGS]),
          },
        });
        const panel = await openPanel(q, observed);
        const alert = await within(panel).findByRole("alert");
        expect(within(panel).queryByText("You may not view what this service reports.")).toBeNull();
        fail = false;
        fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
        expect(await within(panel).findByText("Participants")).toBeTruthy();
        expect(within(panel).queryByRole("alert")).toBeNull();
      });

      it("says the permission sentence for a 403 on every read", async () => {
        const refuse = () => reply({ status: 403, title: "Forbidden", detail: "no" }, 403);
        const q = await mount({ id: CODEC, rels: { relationships: [observed] }, routes: { [VALUES]: refuse, [EVENTS]: refuse, [LOGS]: refuse } });
        const panel = await openPanel(q, observed);
        expect(await within(panel).findByText("You may not view what this service reports.")).toBeTruthy();
        expect(within(panel).queryByRole("alert")).toBeNull();
      });
    });

    describe("the address", () => {
      const relatedKey = (r: Relationship) => `downstream:component:${r.upstream_id}`;
      const stale = (key: string) => window.history.replaceState(null, "", `/?related=${encodeURIComponent(key)}`);

      it("drops a ?related= that names nothing, by replacing, once the relationships have been read", async () => {
        stale(`downstream:component:${uuidFor("gone")}`);
        const before = window.history.length;
        const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        expect(screen.queryByTestId("related-panel")).toBeNull();
        expect(window.history.length).toBe(before);
        expect(q.getByTestId("relationships")).toBeTruthy();
      });

      it("keeps a ?related= that names a row, and opens its panel", async () => {
        stale(relatedKey(observed));
        await mount({ id: CODEC, rels: { relationships: [observed] } });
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
          rels: { relationships: [observed] },
          routes: {
            [END]: () => {
              gone = true;
              return reply(null, 204);
            },
            [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: gone ? [] : [observed] }),
          },
        });
        await openPanel(q, observed);
        expect(window.location.search).toContain("related=");
        fireEvent.click(screen.getByRole("button", { name: "End: Observed by UCC Platform" }));
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        await waitFor(() => expect(screen.queryByTestId("related-panel")).toBeNull());
      });

      it("closes as its own step, so Back opens the panel again, and gives the focus back to its row", async () => {
        const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
        const start = window.history.length;
        await openPanel(q, observed);
        expect(window.history.length).toBe(start + 1);
        fireEvent.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(window.location.search).not.toContain("related="));
        expect(window.history.length).toBe(start + 2);
        await waitFor(() => expect(document.activeElement).toBe(within(row(q, observed)).getByRole("button", { name: /: what it reports$/ })));
      });
    });

    it("says a reader may not view what the service reports, when every read refuses", async () => {
      const refuse = () => reply({ status: 404, title: "Not Found", detail: "component not found" }, 404);
      const q = await mount({
        id: CODEC,
        rels: { relationships: [observed] },
        routes: { "/components/{name}/reported/values": refuse, "/components/{name}/reported/events": refuse, "/components/{name}/reported/logs": refuse },
      });
      const panel = await openPanel(q, observed);
      expect(await within(panel).findByText("You may not view what this service reports.")).toBeTruthy();
      expect(within(panel).queryByTestId("related-nothing")).toBeNull();
    });

    it("holds a thing known by two kinds of ID as one row, with each ID and each End in the panel and no ID on the line", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id", upstream_instance: "zr-9", last_reported_at: ago(90) });
      const q = await mount({ id: CODEC, rels: { relationships: [observed, byRoom] } });
      expect(things(q)).toHaveLength(1);
      expect(badges(row(q, observed))).toEqual(["observed by"]);
      expect(flat(row(q, observed))).not.toMatch(/dev-42|zr-9/);
      const panel = await openPanel(q, observed);
      expect(within(panel).getByTestId(`related-rel-${observed.id}`).textContent).toContain("dev-42");
      expect(within(panel).getByTestId(`related-rel-${byRoom.id}`).textContent).toContain("zr-9");
      expect(within(screen.getByRole("dialog").querySelector("footer") as HTMLElement).getAllByRole("button", { name: /^End/ })).toHaveLength(2);
    });

    it("tells two things with one label and no place apart by name, and never by one of the IDs a thing has", async () => {
      const label = { downstream_label: "Codec 1", last_reported_at: ago(60) };
      const first = rel("dev-42", label);
      const byRoom = rel("zr-9", { key: "ucc-room-id", upstream_instance: "zr-9", ...label });
      const other = rel("dev-77", { downstream: "codec-2", downstream_id: uuidFor("codec-2"), ...label });
      const q = await mount({
        rels: { relationships: [first, byRoom, other] },
        components: [...components, { id: uuidFor("codec-2"), name: "codec-2", label: "Codec 1", system_count: 1, actions: ["update"] }],
      });
      const lines = things(q).map(flat);
      expect(lines).toHaveLength(2);
      expect(lines[0]).toContain("codec-1");
      expect(lines[1]).toContain("codec-2");
      for (const l of lines) expect(l).not.toMatch(/dev-42|dev-77|zr-9/);
    });

    it("keeps the search finding any ID of a thing, and counts things", async () => {
      const byRoom = rel("zr-9", { key: "ucc-room-id", upstream_instance: "zr-9" });
      const many = Array.from({ length: 12 }, (_, i) => rel(`other-${i}`, { downstream: `bar-${i}`, downstream_id: uuidFor(`bar-${i}`), downstream_label: `Bar ${i}` }));
      const q = await mount({ rels: { relationships: [observed, byRoom, managed("dev-42"), ...many] } });
      // Three relationships with one codec, and twelve with bars: thirteen things.
      expect(things(q)).toHaveLength(13);
      fireEvent.input(q.getByLabelText("Search relationships"), { target: { value: "zr-9" } });
      expect(things(q).map(flat)).toEqual([expect.stringMatching(/^codec-1/)]);
      expect(badges(things(q)[0]!)).toEqual(["observes", "manages"]);
    });

    it("opens an unmatched row with its ID, count, first and last heard and the value names, and relates from it", async () => {
      let made: Req | undefined;
      const q = await mount({
        rels: { relationships: [observed] },
        unmatched: inbox(annex),
        routes: {
          [MAKE]: (req: Req) => {
            made = req;
            return rel("zr-annex-1", { key: "ucc-room-id", downstream_kind: "system", downstream: "annex", downstream_id: uuidFor("annex") });
          },
        },
      });
      await showUnmatched(q);
      fireEvent.click(q.getByTestId("unmatched-ucc-room-id-zr-annex-1"));
      const panel = await screen.findByTestId("related-panel");
      expect(flat(panel)).toContain("zr-annex-1");
      expect(flat(panel)).toContain("Heard12 times");
      expect(flat(panel)).toContain("First heard10m ago");
      expect(flat(panel)).toContain("Last heard40s ago");
      expect(within(panel).getByText("participant-count")).toBeTruthy();
      fireEvent.click(within(panel).getByRole("button", { name: "Relate zr-annex-1" }));
      fireEvent.change(within(panel).getByRole("combobox"), { target: { value: `system:${uuidFor("annex")}` } });
      fireEvent.click(within(panel).getByRole("button", { name: "Relate zr-annex-1 to the one picked" }));
      await waitFor(() => expect(made).toBeTruthy());
      expect(made!.body).toMatchObject({ key: "ucc-room-id", value: "zr-annex-1", downstream_kind: "system", downstream: uuidFor("annex") });
    });
  });

  // The types a component relies on its upstream by (#3634): what powers it,
  // what it is connected through, what hosts it and what sends it a signal. They
  // are rows of the same card (#3739): a badge each, the outlet or port in its
  // own column, and the words, End and the marks in the side panel.
  describe("on a component that relies on others", () => {
    const BAR = uuidFor("bar-a");
    const PDU = uuidFor("power-1");
    const PANEL = uuidFor("panel-1");
    const SWITCH = uuidFor("switch-1");
    const CORE = uuidFor("core-1");
    const people: Comp[] = [
      { id: BAR, name: "bar-a", label: "Video bar A", system_count: 1, actions: ["update"] },
      { id: PDU, name: "power-1", label: "Power conditioner", system_count: 0, actions: ["update"] },
      { id: PANEL, name: "panel-1", label: "Touch panel", system_count: 1, actions: ["update"] },
      { id: SWITCH, name: "switch-1", label: "Core switch", system_count: 0, actions: ["update"] },
      { id: CORE, name: "core-1", label: "Core router", system_count: 0, actions: ["update"] },
    ];
    const verbs = (type: string) => CATALOG_LIST.find((t) => t.name === type)!;
    const of = (type: string, up: [string, string], down: [string, string], over: Partial<Relationship> = {}): Relationship =>
      ({
        id: uuidFor(`${type}:${down[0]}:${up[0]}:${over.upstream_instance ?? ""}`),
        type,
        by: "hand",
        upstream_kind: "component",
        upstream: up[0],
        upstream_label: people.find((c) => c.name === up[0])?.label,
        upstream_id: up[1],
        upstream_verb: verbs(type).upstream_verb,
        downstream_kind: "component",
        downstream: down[0],
        downstream_label: people.find((c) => c.name === down[0])?.label,
        downstream_id: down[1],
        downstream_verb: verbs(type).downstream_verb,
        created_at: ago(3600),
        ...over,
      }) as Relationship;
    const poweredBy = (instance = "1", over: Partial<Relationship> = {}) => of("power", ["power-1", PDU], ["bar-a", BAR], { upstream_instance: instance, upstream_row: "outlet", ...over });
    const connectedThrough = (instance = "ge3", over: Partial<Relationship> = {}) => of("connection", ["switch-1", SWITCH], ["bar-a", BAR], { upstream_instance: instance, upstream_row: "port", ...over });
    const hostsPanel = () => of("host", ["bar-a", BAR], ["panel-1", PANEL]);
    const mountBar = (rels: Relationship[], opts: Parameters<typeof mount>[0] = {}) =>
      mount({ id: BAR, components: people, rels: { relationships: rels }, ...opts });
    // A row of these types opens a side panel too: what joins the two, and End.
    const openRow = async (q: Mounted, r: Relationship) => {
      fireEvent.click(within(row(q, r)).getByRole("button", { name: /: (details|what it reports)$/ }));
      return await screen.findByTestId("related-panel");
    };
    const foot = () => screen.getByRole("dialog").querySelector("footer") as HTMLElement;

    it("reads a display powered through an outlet and a camera connected through a port, a badge each in the catalog's words, with the outlet or port", async () => {
      const power = poweredBy("3");
      const link = connectedThrough("ge2");
      const q = await mountBar([power, link]);
      expect(flat(row(q, power))).toMatch(/^Power conditioner/);
      expect(badges(row(q, power))).toEqual(["powered by"]);
      expect(badges(row(q, link))).toEqual(["connected through"]);
      // One column for where each is plugged in, headed for the rows it holds.
      expect(q.getByRole("columnheader", { name: "Outlet or port" })).toBeTruthy();
      expect(flat(row(q, power))).toContain("outlet 3");
      expect(flat(row(q, link))).toContain("port ge2");
      // Both are components, so there is no tab bar.
      expect(q.queryByRole("tablist")).toBeNull();
    });

    it("says it in words in the side panel, links the other end's page, and reads no reports", async () => {
      const power = poweredBy("3");
      const q = await mountBar([power]);
      const panel = await openRow(q, power);
      expect(flat(within(panel).getByTestId(`related-rel-${power.id}`))).toContain("Powered by Power conditioner on outlet 3");
      expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${PDU}`);
      // A relationship that carries no data has nothing reported through it.
      expect(q.server.calls.filter((c) => c.path.includes("/reported/"))).toEqual([]);
      expect(within(panel).queryByTestId("related-line")).toBeNull();
    });

    it("reads the same facts from the other side on the PDU's page, outlets in order, under an Outlet column", async () => {
      const out = (n: string, down: [string, string]) => of("power", ["power-1", PDU], down, { upstream_instance: n, upstream_row: "outlet" });
      const ten = out("10", ["panel-1", PANEL]);
      const three = out("3", ["bar-a", BAR]);
      const q = await mount({ id: PDU, components: people, rels: { relationships: [ten, three] } });
      const lines = things(q).map(flat);
      expect(lines[0]).toMatch(/^Video bar A.*3.*powers$/);
      expect(lines[1]).toMatch(/^Touch panel.*10.*powers$/);
      expect(q.getByRole("columnheader", { name: "Outlet" })).toBeTruthy();
    });

    it("holds a PDU's many outlets in one table, 25 first, with a button for the rest and a search", async () => {
      const many = Array.from({ length: 30 }, (_, i) => of("power", ["power-1", PDU], [`bar-${i}`, uuidFor(`bar-${i}`)], { upstream_instance: String(i + 1), upstream_row: "outlet" }));
      const q = await mount({ id: PDU, components: people, rels: { relationships: many } });
      expect(things(q)).toHaveLength(25);
      fireEvent.click(q.getByRole("button", { name: "Show 5 more" }));
      expect(things(q)).toHaveLength(30);
      fireEvent.input(q.getByRole("searchbox", { name: "Search relationships" }), { target: { value: "bar-29" } });
      expect(things(q).map(flat)).toEqual([expect.stringMatching(/^bar-29/)]);
    });

    it("puts what it relies on first, then what relies on it, in one table with no tab bar", async () => {
      const q = await mountBar([hostsPanel(), poweredBy()]);
      const lines = things(q);
      expect(flat(lines[0]!)).toMatch(/^Power conditioner/);
      expect(badges(lines[0]!)).toEqual(["powered by"]);
      expect(flat(lines[1]!)).toMatch(/^Touch panel/);
      expect(badges(lines[1]!)).toEqual(["hosts"]);
      expect(q.queryByRole("tablist")).toBeNull();
    });

    it("has no count line on a page that is not a service", async () => {
      const q = await mountBar([poweredBy(), connectedThrough(), hostsPanel()]);
      expect(q.container.textContent).not.toMatch(/\d+ (upstream|downstream|observed|unmatched)/);
    });

    it("joins one thing's relationships on one port into one row, the port said once", async () => {
      const link = of("connection", ["switch-1", SWITCH], ["bar-a", BAR], { upstream_instance: "ge2", upstream_row: "port" });
      const poe = of("power", ["switch-1", SWITCH], ["bar-a", BAR], { upstream_instance: "ge2", upstream_row: "port" });
      const q = await mountBar([link, poe]);
      expect(things(q)).toHaveLength(1);
      expect(badges(row(q, link))).toEqual(["connected through", "powered by"]);
      expect(q.getByRole("columnheader", { name: "Port" })).toBeTruthy();
      expect(within(row(q, link)).getAllByText("ge2")).toHaveLength(1);
    });

    it("shows the other end's health on a type it relies on, and none on a service's row", async () => {
      const q = await mountBar([connectedThrough(), rel("dev-42", { downstream: "bar-a", downstream_id: BAR })]);
      expect(within(row(q, connectedThrough())).getByText("outage")).toBeTruthy();
      expect(within(row(q, rel("dev-42", { downstream: "bar-a", downstream_id: BAR }))).queryByText("unknown")).toBeNull();
    });

    it("draws no health badge for an end that is healthy: quiet states take no space", async () => {
      const fine = of("connection", ["codec-1", CODEC], ["bar-a", BAR], { upstream_instance: "ge1", upstream_row: "port" });
      const q = await mountBar([fine, connectedThrough()]);
      expect(within(row(q, connectedThrough())).getByText("outage")).toBeTruthy();
      expect(within(row(q, fine)).queryByText("healthy")).toBeNull();
      expect(q.container.textContent).not.toContain("healthy");
    });

    it("marks a port its switch reports down and an outlet its PDU reports off, on the row and in its panel", async () => {
      const down = connectedThrough("ge2", { upstream_state: "down", upstream_off: true });
      const off = poweredBy("3", { upstream_state: "off", upstream_off: true });
      const q = await mountBar([down, off]);
      expect(within(row(q, down)).getByTestId("relationship-mark").textContent).toBe("port ge2 down");
      expect(within(row(q, off)).getByTestId("relationship-mark").textContent).toBe("outlet 3 off");
      const panel = await openRow(q, off);
      expect(within(within(panel).getByTestId(`related-rel-${off.id}`)).getByTestId("relationship-mark").textContent).toBe("outlet 3 off");
    });

    it("marks nothing for an outlet or a port that is on", async () => {
      const q = await mountBar([poweredBy("4", { upstream_state: "on" }), connectedThrough("ge1", { upstream_state: "up" })]);
      expect(q.queryByTestId("relationship-mark")).toBeNull();
    });

    it("explains a mark on focus, naming the upstream", async () => {
      const down = connectedThrough("ge2", { upstream_state: "down", upstream_off: true });
      const q = await mountBar([down]);
      fireEvent.keyDown(document.body, { key: "Tab" });
      within(row(q, down)).getByTestId("relationship-mark").focus();
      expect((await screen.findByRole("tooltip")).textContent).toContain("Core switch reports port ge2 down");
    });

    it("marks the same port on the switch's own page", async () => {
      const down = connectedThrough("ge2", { upstream_state: "down", upstream_off: true });
      const q = await mount({ id: SWITCH, components: people, rels: { relationships: [down] } });
      expect(within(row(q, down)).getByTestId("relationship-mark").textContent).toBe("port ge2 down");
    });

    it("marks the outlet that is off on a PDU's row and leaves the others plain", async () => {
      const out = (n: string, down: [string, string], over: Partial<Relationship> = {}) => of("power", ["power-1", PDU], down, { upstream_instance: n, upstream_row: "outlet", ...over });
      const off = out("3", ["bar-a", BAR], { upstream_state: "off", upstream_off: true });
      const on = out("4", ["panel-1", PANEL], { upstream_state: "on" });
      const q = await mount({ id: PDU, components: people, rels: { relationships: [off, on] } });
      expect(within(row(q, off)).getByTestId("relationship-mark").textContent).toBe("outlet 3 off");
      expect(within(row(q, on)).queryByTestId("relationship-mark")).toBeNull();
    });

    it("says not reported yet for an outlet its PDU never listed, and missing since for one that went", async () => {
      const never = poweredBy("9", { presence: "never_reported" });
      const gone = connectedThrough("ge5", { presence: "missing", missing_since: ago(300) });
      const live = of("connection", ["core-1", CORE], ["bar-a", BAR], { upstream_instance: "ge1", upstream_row: "port", presence: "live" });
      const q = await mountBar([never, gone, live]);
      expect(flat(row(q, never))).toContain("not reported yet");
      expect(flat(row(q, gone))).toContain("missing 5m");
      expect(flat(row(q, live))).not.toMatch(/reported|missing/);
    });

    it("names the row of the downstream too", async () => {
      const two = poweredBy("3", { downstream_instance: "2", downstream_row: "supply" });
      const q = await mountBar([two]);
      expect(flat(row(q, two))).toContain("3, supply 2");
      const panel = await openRow(q, two);
      expect(flat(within(panel).getByTestId(`related-rel-${two.id}`))).toContain("Powered by Power conditioner on outlet 3, supply 2");
    });

    it("marks the upstream that is holding this component right now", async () => {
      const q = await mountBar([poweredBy()], { holdBy: PDU });
      expect(within(row(q, poweredBy())).getByTestId("relationship-holding")).toBeTruthy();
    });

    it("names a holder further up the chain that is not a direct upstream", async () => {
      const q = await mountBar([connectedThrough()], { holdBy: CORE });
      expect(within(row(q, connectedThrough())).queryByTestId("relationship-holding")).toBeNull();
      const note = q.getByTestId("relationship-held-through");
      expect(within(note).getByRole("link", { name: "Core router" }).getAttribute("href")).toBe(`/components/${CORE}`);
    });

    it("still says it is held when the holder is one the reader cannot open, naming nothing (#3040)", async () => {
      const q = await mountBar([connectedThrough()], { holdBy: "" });
      const note = q.getByTestId("relationship-held-through");
      expect(note.textContent).toContain("a component you cannot open");
      expect(within(note).queryByRole("link")).toBeNull();
    });

    it("shows no hold when nothing gates it", async () => {
      const q = await mountBar([poweredBy()]);
      expect(q.queryByTestId("relationship-holding")).toBeNull();
      expect(q.queryByTestId("relationship-held-through")).toBeNull();
    });

    it("counts what it cannot read, never naming it", async () => {
      const q = await mountBar([poweredBy()], { rels: { relationships: [poweredBy()], hidden_upstreams: 2, hidden_downstreams: 1 } });
      expect(q.container.textContent).toContain("and 3 more you cannot see");
    });

    it("lists every row to a viewer and offers no add, and no end in the panel", async () => {
      const q = await mountBar([poweredBy(), hostsPanel()], { canUpdate: false });
      expect(badges(row(q, poweredBy()))).toEqual(["powered by"]);
      expect(q.queryByRole("button", { name: /^(Add upstream|End)/ })).toBeNull();
      await openRow(q, poweredBy());
      expect(screen.queryByRole("button", { name: /^End/ })).toBeNull();
      expect(screen.getByRole("dialog").querySelector("footer")).toBeNull();
    });

    describe("ending one", () => {
      it("asks first from the side panel's foot, says what it stops explaining, and the card loses the row", async () => {
        const asked = answerConfirms(true);
        let gone = false;
        const power = poweredBy("3");
        const q = await mountBar([power], {
          routes: {
            [END]: () => {
              gone = true;
              return reply(null, 204);
            },
            [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: gone ? [] : [power] }),
          },
        });
        // End is not on the row.
        expect(within(row(q, power)).queryByRole("button", { name: /^End/ })).toBeNull();
        await openRow(q, power);
        fireEvent.click(within(foot()).getByRole("button", { name: "End: Powered by Power conditioner on outlet 3" }));
        await waitFor(() => expect(q.server.callsTo("DELETE", `/relationships/${power.id}`)).toHaveLength(1));
        expect(asked.mock.calls[0]![0]).toContain('End "Powered by Power conditioner on outlet 3"?');
        expect(asked.mock.calls[0]![0]).toContain("Power conditioner stopping no longer explains or holds Video bar A");
        await waitFor(() => expect(q.queryByTestId(`relationship-${power.id}`)).toBeNull());
      });

      it("ends nothing when the confirm is cancelled", async () => {
        answerConfirms(false);
        const q = await mountBar([poweredBy()]);
        await openRow(q, poweredBy());
        fireEvent.click(within(foot()).getByRole("button", { name: /^End: Powered by/ }));
        await q.server.settle();
        expect(q.server.calls.filter((c) => c.method !== "GET")).toHaveLength(0);
      });

      it("shows a refusal in the panel and keeps the row", async () => {
        answerConfirms(true);
        const q = await mountBar([poweredBy()], { routes: { [END]: () => reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403) } });
        const panel = await openRow(q, poweredBy());
        fireEvent.click(within(foot()).getByRole("button", { name: /^End: Powered by/ }));
        expect((await within(panel).findByRole("alert")).textContent).toContain("Not allowed: outside your component:update scope");
        expect(badges(row(q, poweredBy()))).toEqual(["powered by"]);
      });

      it("asks only read on the upstream of a host or a signal, and update on both for a power", async () => {
        const host = of("host", ["power-1", PDU], ["bar-a", BAR]);
        const power = poweredBy();
        const readOnlyUpstream = people.map((c) => (c.id === PDU ? { ...c, actions: ["read"] } : c));
        const q = await mountBar([host, power], { components: readOnlyUpstream });
        // One thing, two relationships: one row.
        expect(things(q)).toHaveLength(1);
        await openRow(q, host);
        expect(within(foot()).getByRole("button", { name: /^End: Runs on/ })).toBeTruthy();
        expect(within(foot()).queryByRole("button", { name: /^End: Powered by/ })).toBeNull();
      });
    });

    describe("adding an upstream", () => {
      const open = async (q: Mounted) => {
        fireEvent.click(q.getByRole("button", { name: "Add upstream" }));
        await q.server.settle();
      };
      const post = (q: Mounted) => q.server.callsTo("POST", "/relationships");

      it("offers the catalog's types in the downstream's words, and never reads them before it opens", async () => {
        const q = await mountBar([], { canUpdate: true });
        expect(q.server.callsTo("GET", "/relationship-types")).toHaveLength(0);
        await open(q);
        const options = [...(q.getByLabelText("Relationship type") as HTMLSelectElement).options].map((o) => o.textContent);
        expect(options).toEqual(["Connected through", "Runs on", "Powered by", "Gets signal from"]);
        // A record is made from a service's Unmatched list, not here.
        expect(options).not.toContain("Observed by");
      });

      it("filters the picker and never offers the component itself", async () => {
        const q = await mountBar([poweredBy()]);
        await open(q);
        const picker = q.getByLabelText("Upstream component") as HTMLSelectElement;
        const names = () => [...picker.options].map((o) => o.textContent);
        expect(names()).not.toContain("Video bar A");
        expect(names()).toContain("Core switch");
        fireEvent.input(q.getByLabelText("Filter components"), { target: { value: "switch" } });
        expect(names().filter((n) => n && !n.startsWith("Pick"))).toEqual(["Core switch"]);
      });

      it("holds Add until a power relationship names its outlet, labelled by the catalog's rows", async () => {
        const q = await mountBar([poweredBy()]);
        await open(q);
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
        const add = q.getByRole("button", { name: "Add relationship" }) as HTMLButtonElement;
        expect(add.disabled).toBe(true);
        fireEvent.input(q.getByLabelText("Outlet, port or output"), { target: { value: "4" } });
        expect(add.disabled).toBe(false);
      });

      it("makes a power relationship with its outlet, and the card gains the row", async () => {
        const made = poweredBy("4");
        let did = false;
        const q = await mountBar([connectedThrough()], {
          routes: {
            [MAKE]: () => {
              did = true;
              return made;
            },
            [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: did ? [connectedThrough(), made] : [connectedThrough()] }),
          },
        });
        await open(q);
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: PDU } });
        fireEvent.input(q.getByLabelText("Outlet, port or output"), { target: { value: "4" } });
        fireEvent.click(q.getByRole("button", { name: "Add relationship" }));
        await waitFor(() => expect(post(q)).toHaveLength(1));
        expect(post(q)[0]!.body).toEqual({ type: "power", upstream: PDU, downstream: BAR, downstream_kind: "component", upstream_instance: "4" });
        await waitFor(() => expect(badges(row(q, made))).toEqual(["powered by"]));
        expect(flat(row(q, made))).toContain("outlet 4");
        expect(q.queryByTestId("relationship-form")).toBeNull();
      });

      it("offers an optional port on a connection and sends it", async () => {
        const q = await mountBar([poweredBy()], { routes: { [MAKE]: () => connectedThrough("ge3") } });
        await open(q);
        fireEvent.change(q.getByLabelText("Relationship type"), { target: { value: "connection" } });
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
        const add = q.getByRole("button", { name: "Add relationship" }) as HTMLButtonElement;
        expect(add.disabled).toBe(false);
        fireEvent.input(q.getByLabelText("Port"), { target: { value: "ge3" } });
        fireEvent.click(add);
        await waitFor(() => expect(post(q)[0]?.body).toEqual({ type: "connection", upstream: SWITCH, downstream: BAR, downstream_kind: "component", upstream_instance: "ge3" }));
      });

      it("asks what a signal carries and sends it, with no outlet or port", async () => {
        const q = await mountBar([poweredBy()], { routes: { [MAKE]: () => of("signal", ["switch-1", SWITCH], ["bar-a", BAR], { carries: "audio" }) } });
        await open(q);
        fireEvent.change(q.getByLabelText("Relationship type"), { target: { value: "signal" } });
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
        expect(q.queryByLabelText("Port")).toBeNull();
        fireEvent.change(q.getByLabelText("What it carries"), { target: { value: "audio" } });
        fireEvent.click(q.getByRole("button", { name: "Add relationship" }));
        await waitFor(() => expect(post(q)[0]?.body).toEqual({ type: "signal", upstream: SWITCH, downstream: BAR, downstream_kind: "component", carries: "audio" }));
      });

      it("makes a host relationship with no row", async () => {
        const q = await mountBar([poweredBy()], { routes: { [MAKE]: () => of("host", ["switch-1", SWITCH], ["bar-a", BAR]) } });
        await open(q);
        fireEvent.change(q.getByLabelText("Relationship type"), { target: { value: "host" } });
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
        fireEvent.click(q.getByRole("button", { name: "Add relationship" }));
        await waitFor(() => expect(post(q)[0]?.body).toEqual({ type: "host", upstream: SWITCH, downstream: BAR, downstream_kind: "component" }));
      });

      it("shows the server's refusal of a loop in place and keeps the form open", async () => {
        const q = await mountBar([poweredBy()], {
          routes: { [MAKE]: () => reply({ status: 409, title: "Conflict", detail: "the upstream already relies on this component, so this would close a loop" }, 409) },
        });
        await open(q);
        fireEvent.change(q.getByLabelText("Relationship type"), { target: { value: "host" } });
        fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: PANEL } });
        fireEvent.click(q.getByRole("button", { name: "Add relationship" }));
        expect((await q.findByRole("alert")).textContent).toContain("would close a loop");
        expect(q.getByTestId("relationship-form")).toBeTruthy();
      });

      it("is not offered on a system, nor to a caller who may not update", async () => {
        const sys = await mount({ kind: "system", systemRels: { relationships: [onSystem("R-1", "boardroom-a")] } });
        expect(sys.queryByRole("button", { name: "Add upstream" })).toBeNull();
        cleanup();
        const ro = await mountBar([poweredBy()], { canUpdate: false });
        expect(ro.queryByRole("button", { name: "Add upstream" })).toBeNull();
      });
    });

    describe("proposed", () => {
      const approval = (over: Record<string, unknown> = {}, evidence?: object[]): ApprovalBody =>
        ({
          id: uuidFor("prop-1"),
          kind: "relationship_proposal",
          state: "waiting",
          summary: "Core switch connects Video bar A on port ge1",
          can_approve: true,
          permission: "component:update",
          proposed_at: new Date().toISOString(),
          subjects: [],
          requires: [],
          evidence: evidence ?? [
            { table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "bar-a", port: "ge1" },
            { table: "dot1qTpFdbTable", row: "1.2.0.0.0.0.1", field: "dot1qTpFdbAddress", value: "02:00:00:00:00:01", port: "ge1" },
          ],
          details: {
            relationship: {
              type: "connection",
              upstream: "switch-1",
              upstream_label: "Core switch",
              upstream_id: SWITCH,
              upstream_instance: "ge1",
              upstream_row: "port",
              downstream: "bar-a",
              downstream_label: "Video bar A",
              downstream_id: BAR,
              downstream_kind: "component",
              source: "switch-tables",
              observed_at: new Date().toISOString(),
              ...over,
            },
          },
        }) as unknown as ApprovalBody;
      const list = (q: Mounted) => q.getByTestId("relationship-proposals");
      const approve = "Approve Video bar A connected through Core switch on port ge1";
      const reject = "Reject Video bar A connected through Core switch on port ge1";

      it("lists an open proposal in the type's words with its evidence, applied to nothing yet", async () => {
        const q = await mountBar([poweredBy()], { proposals: [approval()] });
        expect(flat(list(q).querySelector("li")!)).toContain("Video bar A connected through Core switch on port ge1");
        expect(within(list(q)).getByText(/names itself bar-a/)).toBeTruthy();
        expect(within(list(q)).getByText(/learned this component's MAC address 02:00:00:00:00:01 on ge1/)).toBeTruthy();
        expect(within(list(q)).getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}`);
        // Proposed is not recorded: the table still holds the PDU alone.
        expect(things(q).map(flat)).toEqual([expect.stringMatching(/^Power conditioner/)]);
        expect(q.container.textContent).toContain("1 to review");
      });

      it("shows a page that has only proposals", async () => {
        const q = await mountBar([], { proposals: [approval()], canUpdate: false });
        expect(list(q)).toBeTruthy();
      });

      it("flags an entry that puts the component on another port", async () => {
        const q = await mountBar([], { proposals: [approval({}, [{ table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge4" }])] });
        expect(within(list(q)).getByTestId("relationship-proposal-disagrees").textContent).toContain("ge4");
      });

      it("approves a proposal, and the relationship it records replaces it", async () => {
        let approved = false;
        const recorded = connectedThrough("ge1");
        const q = await mountBar([poweredBy()], {
          proposals: [approval()],
          routes: {
            "POST /approvals:approve": () => {
              approved = true;
              return { results: [{ id: uuidFor("prop-1"), result: "approved" }], decided: 1, approved: 1, rejected: 0, refused: 0 };
            },
            "/approvals": () => ({ items: approved ? [] : [approval()], hidden: 0, waiting: approved ? 0 : 1, more: false }),
            [COMPONENT_RELS]: () => ({ component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: approved ? [poweredBy(), recorded] : [poweredBy()] }),
          },
        });
        fireEvent.click(within(list(q)).getByRole("button", { name: approve }));
        await waitFor(() => expect(q.server.callsTo("POST", "/approvals:approve").map((c) => c.body)).toEqual([{ ids: [uuidFor("prop-1")] }]));
        await waitFor(() => expect(q.queryByTestId("relationship-proposals")).toBeNull());
        expect(badges(row(q, recorded))).toEqual(["connected through"]);
        expect(flat(row(q, recorded))).toContain("port ge1");
      });

      it("rejects a proposal, recording nothing", async () => {
        let rejected = false;
        const q = await mountBar([poweredBy()], {
          proposals: [approval()],
          routes: {
            "POST /approvals:reject": () => {
              rejected = true;
              return { results: [{ id: uuidFor("prop-1"), result: "rejected" }], decided: 1, approved: 0, rejected: 1, refused: 0 };
            },
            "/approvals": () => ({ items: rejected ? [] : [approval()], hidden: 0, waiting: rejected ? 0 : 1, more: false }),
          },
        });
        fireEvent.click(within(list(q)).getByRole("button", { name: reject }));
        await waitFor(() => expect(q.server.callsTo("POST", "/approvals:reject").map((c) => c.body)).toEqual([{ ids: [uuidFor("prop-1")] }]));
        await waitFor(() => expect(q.queryByTestId("relationship-proposals")).toBeNull());
        expect(things(q).map(flat).join(" ")).not.toContain("Core switch");
      });

      it("shows a refused decision in place and keeps the proposal", async () => {
        const q = await mountBar([poweredBy()], {
          proposals: [approval()],
          routes: { "POST /approvals:approve": () => ({ results: [{ id: uuidFor("prop-1"), result: "refused", reason: "Needs update on Video bar A" }], decided: 0, approved: 0, rejected: 0, refused: 1 }) },
        });
        fireEvent.click(within(list(q)).getByRole("button", { name: approve }));
        await waitFor(() => expect(within(list(q)).getByRole("alert").textContent).toContain("Needs update on Video bar A"));
        expect(list(q)).toBeTruthy();
      });

      it("shows proposals read-only to a viewer who cannot decide them", async () => {
        const q = await mountBar([poweredBy()], { canUpdate: false, canDecide: false, proposals: [approval()] });
        expect(within(list(q)).queryByRole("button")).toBeNull();
      });
    });
  });

  describe("read only", () => {
    it("shows every row and offers no way to make or end one to a caller who cannot update this page", async () => {
      const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
      const panel = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1") });
      const q = await mount({ canUpdate: false, rels: { relationships: [boardroom, panel] }, unmatched: inbox(annex) });
      expect(flat(row(q, boardroom))).toContain("Boardroom A");
      await showUnmatched(q);
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
      expect(q.queryByRole("button", { name: /^(End|Manage|Relate)/ })).toBeNull();
    });
  });

  describe("states", () => {
    it("draws nothing while it loads, and no empty box, not even for a caller who may add", async () => {
      const q = await mount({ settle: false, rels: { relationships: [rel("dev-42")] } });
      expect(q.container.textContent).toBe("");
      await q.server.settle();
      expect(q.getByTestId("relationships")).toBeTruthy();
    });

    it("renders nothing on a quiet component its caller may not update, and reads no list for it", async () => {
      const q = await mount({ canUpdate: false, rels: { relationships: [] }, unmatched: inbox() });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("");
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations", "/relationship-types", "/views/fleet"].includes(c.path))).toEqual([]);
    });

    it("keeps the heading and Add upstream on a quiet component its caller may update, and reads no list until the form opens", async () => {
      const q = await mount({ rels: { relationships: [] }, unmatched: inbox() });
      expect(q.getByTestId("relationships")).toBeTruthy();
      expect(q.container.textContent).toContain("Nothing is related to it yet.");
      expect(q.getByRole("button", { name: "Add upstream" })).toBeTruthy();
      expect(q.server.calls.filter((c) => ["/systems", "/components", "/locations", "/relationship-types"].includes(c.path))).toEqual([]);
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
          [COMPONENT_RELS]: () => (fail ? reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) : { component: "x", hidden_downstreams: 0, hidden_upstreams: 0, relationships: [rel("dev-42")] }),
        },
      });
      const alert = await q.findByRole("alert");
      expect(alert.textContent).toContain("Could not read its relationships");
      fail = false;
      fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
      await waitFor(() => expect(badges(q.getByTestId("relationships"))).toEqual(["observed by"]));
      expect(q.queryByRole("alert")).toBeNull();
    });
  });
});

import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, screen, waitFor, within } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Relationship } from "../lib/relationships";
import { type UnmatchedRecords } from "../lib/service_records";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Location } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { ago as agoMs, freezeClock } from "../testing/clock";


// The Relationships panel on a component's or a system's page (#3633, Epic
// #3624): one sentence per live relationship from this page's side, a
// service's records under it (observed, and Unmatched), making and ending one
// in place, and nothing at all on a quiet page. A fake API server answers the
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
    // The side panel's reads: nothing reported unless a test says otherwise.
    "/components/{name}/reported/values": { component: "x", values: [], total: 0, hidden: 0 },
    "/components/{name}/reported/events": { component: "x", events: [], more: false, hidden: 0 },
    "/components/{name}/reported/logs": { component: "x", logs: [], more: false, hidden: 0 },
    ...opts.routes,
  });
  const result = render(() => <RelationshipsPanel kind={kind} id={opts.id ?? (kind === "system" ? uuidFor("boardroom-a") : PLATFORM)} canUpdate={opts.canUpdate ?? true} />);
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

    it("leaves out a relationship of a type that is not its own", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed, rel("x", { type: "power" })] } });
      expect(things(q)).toHaveLength(1);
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
      expect(flat(unmatched)).toContain("12 times");
      expect(flat(unmatched)).not.toContain("heard 12");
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

    describe("what the driver's match says", () => {
      const codec9 = { ...annex, key: "ucc-device-id", value: "dev-9",
        says: [{ key: "manufacturer", label: "Manufacturer", value: "Acme" }, { key: "model-number", label: "Model number", value: "Kit 5" }, { key: "serial-number", label: "Serial number", value: "SN1" }],
        match: { outcome: "several", found: 2, differs_from_link: false, field: "Serial number", reason: "More than one component has serial number SN1",
          candidates: [{ kind: "component", id: CODEC, name: "codec-1", label: "Codec 1" }] } };

      it("says what an unmatched thing is, and why it is not linked, naming only those the server named", async () => {
        const q = await mount({ rels: bound, unmatched: inbox(codec9) });
        await showUnmatched(q);
        const u = q.getByTestId("unmatched-ucc-device-id-dev-9");
        expect(flat(u)).toContain("Acme Kit 5");
        expect(flat(u)).toContain("Serial number SN1");
        expect(flat(u)).toContain("More than one component has serial number SN1");
        expect(within(u).getByRole("link", { name: "Codec 1" }).getAttribute("href")).toBe(`/components/${CODEC}`);
        // The server stops counting at two, so the rest are never counted.
        expect(flat(u)).toContain("Codec 1 and more");
        expect(q.getByTestId("relationships").textContent).not.toMatch(/record/i);
      });

      it("keeps a serial number on one line, so it can be read and compared whole", async () => {
        const reason = "More than one component has serial number SN-4BE6B5B0E6";
        const q = await mount({ rels: bound, unmatched: inbox({ ...codec9, match: { ...codec9.match, reason } }) });
        await showUnmatched(q);
        const u = q.getByTestId("unmatched-ucc-device-id-dev-9");
        expect(flat(u)).toContain(reason);
        expect(within(u).getByText("SN-4BE6B5B0E6").className).toContain("whitespace-nowrap");
      });

      it("finds an unmatched thing by its serial number", async () => {
        const many = Array.from({ length: 13 }, (_, i) => ({ ...annex, value: `zr-${i}` }));
        const q = await mount({ rels: bound, unmatched: inbox(codec9, ...many) });
        await showUnmatched(q);
        fireEvent.input(q.getByLabelText("Search relationships"), { target: { value: "sn1" } });
        expect(q.getByTestId("unmatched-ucc-device-id-dev-9")).toBeTruthy();
        expect(q.queryByTestId("unmatched-ucc-room-id-zr-3")).toBeNull();
      });

      const matched = (over: object = {}, r: Partial<Relationship> = {}) =>
        rel("dev-42", { by: "match", last_reported_at: ago(5), ...r, match: { outcome: "matched", found: 1, candidates: [], differs_from_link: false, field: "Serial number", ...over } } as Partial<Relationship>);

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
        const r = matched({ differs_from_link: true, reason: "The driver matches it to another component, by serial number SN1", candidates: [{ kind: "component", id: uuidFor("panel-1"), name: "panel-1" }] });
        const q = await mount({ rels: { relationships: [r] } });
        const note = within(row(q, r)).getByTestId("match-differs");
        expect(flat(note)).toBe("The driver matches it to another component, by serial number SN1: panel-1");
        expect(within(note).getByRole("link", { name: "panel-1" })).toBeTruthy();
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

    it("says why two things with one serial number link to neither", async () => {
      const twin = (value: string) => ({
        ...annex, key: "ucc-device-id", value, values: [],
        says: [{ key: "serial-number", label: "Serial number", value: "SN2" }],
        match: { outcome: "shared", found: 1, differs_from_link: false, field: "Serial number",
          reason: "Something else this service reports has serial number SN2 too, so neither links by itself", candidates: [] },
      });
      const q = await mount({ rels: { relationships: [rel("dev-42")] }, unmatched: inbox(twin("dev-7"), twin("dev-8")) });
      await showUnmatched(q);
      for (const id of ["dev-7", "dev-8"]) {
        expect(flat(q.getByTestId(`unmatched-ucc-device-id-${id}`))).toContain("so neither links by itself");
      }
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
    it("draws nothing while it loads, and no empty box", async () => {
      const q = await mount({ settle: false, rels: { relationships: [rel("dev-42")] } });
      expect(q.container.textContent).toBe("");
      await q.server.settle();
      expect(q.getByTestId("relationships")).toBeTruthy();
    });

    it("renders nothing on a quiet component, and reads no list for it", async () => {
      const q = await mount({ rels: { relationships: [] }, unmatched: inbox() });
      expect(q.queryByTestId("relationships")).toBeNull();
      expect(q.container.textContent).toBe("");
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

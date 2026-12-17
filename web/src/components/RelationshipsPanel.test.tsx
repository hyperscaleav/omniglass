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
import { fmtTime } from "../lib/format";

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
    ...opts.routes,
  });
  const result = render(() => <RelationshipsPanel kind={kind} id={opts.id ?? (kind === "system" ? uuidFor("boardroom-a") : PLATFORM)} canUpdate={opts.canUpdate ?? true} />);
  if (opts.settle ?? true) await server.settle();
  return { ...result, server };
}

type Mounted = Awaited<ReturnType<typeof mount>>;
const row = (q: Mounted, r: Relationship) => q.getByTestId(`relationship-${r.id}`);
const flat = (el: Element) => el.textContent!.replace(/\s+/g, " ").trim();

describe("RelationshipsPanel", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  describe("on a codec", () => {
    const observed = rel("dev-42", { last_reported_at: ago(120) });
    const manages = managed("dev-42");

    it("reads each fact as its own sentence, observed and managed", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [manages, observed] } });
      const lines = [...q.getByTestId("relationships").querySelectorAll("li")].map(flat);
      expect(lines[0]).toMatch(/^Observed by UCC Platform/);
      expect(lines[1]).toMatch(/^Managed by UCC Platform/);
      // The other end is a link to its own page.
      expect(within(row(q, observed)).getByRole("link", { name: "UCC Platform" }).getAttribute("href")).toBe(`/components/${PLATFORM}`);
    });

    it("keeps the ID the service uses off the line, and shows it when the name takes focus", async () => {
      const q = await mount({ id: CODEC, rels: { relationships: [observed] } });
      expect(flat(row(q, observed))).not.toContain("dev-42");
      expect(q.getByTestId("relationships").textContent).not.toMatch(/record/i);
      fireEvent.keyDown(document.body, { key: "Tab" });
      within(row(q, observed)).getByRole("link", { name: "UCC Platform" }).focus();
      expect((await screen.findByRole("tooltip")).textContent).toContain("ID in UCC Platform: dev-42");
    });

    it("says nothing about time on a row that is fresh, and when it last reported on the name's tip", async () => {
      const live = rel("dev-42", { last_reported_at: ago(7), presence: "live" });
      const q = await mount({ id: CODEC, rels: { relationships: [live] } });
      expect(flat(row(q, live))).toBe("Observed by UCC Platform");
      fireEvent.keyDown(document.body, { key: "Tab" });
      within(row(q, live)).getByRole("link", { name: "UCC Platform" }).focus();
      const tip = (await screen.findByRole("tooltip")).textContent!;
      expect(tip).toContain("ID in UCC Platform: dev-42");
      expect(tip).toContain("Last reported 7s ago");
      expect(tip).toContain(fmtTime(ago(7)));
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
      expect(flat(row(q, port))).toContain("Managed by UCC Platform on port 3");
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
      expect(q.container.querySelectorAll("li").length).toBe(1);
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
      fireEvent.click(q.getByRole("button", { name: "End: Managed by UCC Platform" }));
      await waitFor(() => expect(del).toBe(`/relationships/${manages.id}`));
      expect(asked.mock.calls[0]![0]).toContain('End "Managed by UCC Platform"?');
      expect(asked.mock.calls[0]![0]).toContain("Commands can no longer be sent through it");
      await waitFor(() => expect(q.queryByTestId(`relationship-${manages.id}`)).toBeNull());
      expect(q.getByTestId(`relationship-${observed.id}`)).toBeTruthy();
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
      const line = flat(row(q, obs));
      expect(line).toBe("Observed by ucc-platform");
      expect(q.container.textContent).toContain("and 1 more you cannot see");
      expect(within(row(q, obs)).getByRole("link", { name: "ucc-platform" }).getAttribute("href")).toBe(`/components/${PLATFORM}`);
    });

    it("names the service by its label when it has one", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [{ ...obs, upstream_label: "Meeting Platform" }] } });
      expect(flat(row(q, obs))).toContain("Observed by Meeting Platform");
    });

    it("never asks for a service's unmatched records", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [obs] } });
      expect(q.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
    });

    it("can end an observation when the caller may update the system and the service", async () => {
      const q = await mount({ kind: "system", id: SYS, systemRels: { relationships: [obs] } });
      expect(q.getByRole("button", { name: "End: Observed by ucc-platform" })).toBeTruthy();
    });
  });

  describe("on a service", () => {
    const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
    const annexRel = onSystem("zr-annex-1", "annex", "Annex");
    const bound: Body = { relationships: [boardroom, onSystem("zr-huddle-north", "huddle-north", "Huddle North")], hidden_downstreams: 2 };

    it("lists each record with what it lands on, as Observes sentences, with counts", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      expect(flat(row(q, boardroom))).toContain("Observes Boardroom A");
      expect(within(row(q, boardroom)).getByRole("link", { name: "Boardroom A" }).getAttribute("href")).toBe(`/systems/${uuidFor("boardroom-a")}`);
      expect(q.container.textContent).toContain("2 observed · 1 unmatched");
      expect(q.container.textContent).toContain("and 2 more you cannot see");
    });

    it("lists systems and components under a heading each, with how many, one not mixed into the other", async () => {
      const codec = rel("dev-42", { downstream_label: "Codec 1" });
      const q = await mount({ rels: { relationships: [codec, onSystem("zr-huddle-north", "huddle-north", "Huddle North"), managed("dev-42", { downstream_label: "Codec 1" }), boardroom] } });
      const lines = (name: string) => [...q.getByRole("list", { name }).querySelectorAll("li")].map(flat);
      expect(lines("Systems")).toEqual([expect.stringMatching(/^Observes Boardroom A/), expect.stringMatching(/^Observes Huddle North/)]);
      // Observed and managed are two lines about one component, so one is counted.
      expect(lines("Components")).toEqual([expect.stringMatching(/^Observes Codec 1/), expect.stringMatching(/^Manages Codec 1/)]);
      expect(q.getByText("Systems (2)")).toBeTruthy();
      expect(q.getByText("Components (1)")).toBeTruthy();
    });

    it("lists components that share a label in the order of the systems they are in", async () => {
      const huddles = ["Huddle 2", "Huddle 10", "Huddle 1"].map((label) => ({ ...systems[0]!, id: uuidFor(label), name: label.toLowerCase().replace(" ", "-"), label }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const q = await mount({ rels: { relationships: rels }, systems: [...systems, ...huddles], components: [...components, ...bars] });
      const lines = [...q.getByRole("list", { name: "Components" }).querySelectorAll("li")].map(flat);
      expect(lines.map((l) => /Huddle \d+/.exec(l)?.[0])).toEqual(["Huddle 1", "Huddle 2", "Huddle 10"]);
    });

    it("draws no heading with nothing under it, and none over what this page relies on", async () => {
      const q = await mount({ rels: { relationships: [boardroom] } });
      expect(q.getByText("Systems (1)")).toBeTruthy();
      expect(q.queryByText(/^Components/)).toBeNull();
      cleanup();
      const codec = await mount({ id: CODEC, rels: { relationships: [rel("dev-42")] } });
      expect(codec.queryByText(/^(Systems|Components)/)).toBeNull();
    });

    it("names a system with the address of the place it sits at", async () => {
      const room = { id: uuidFor("room-12-01"), name: "hq-tower-12-01", label: "Hq Tower 12 01" } as unknown as Location;
      const placed = systems.map((s) => (s.name === "boardroom-a" ? { ...s, label: "Curie", location_id: room.id, location: room.name } : s));
      const q = await mount({ systems: placed, locations: [room], rels: { relationships: [onSystem("zr-boardroom-a", "boardroom-a", "Curie")] } });
      const link = within(q.getByTestId("relationships")).getByRole("link", { name: /^Curie/ });
      expect(within(link).getByText("Hq Tower 12 01", { selector: "[data-system-address]" })).toBeTruthy();
    });

    it("tells components that share a label apart by the system each is in, on a row, in the picker and in the filter", async () => {
      const bars: Comp[] = ["boardroom-a", "annex"].map((system) => ({
        id: uuidFor(`bar-${system}`), name: `bar-${system}`, label: "Conferencing Bar", system, system_id: uuidFor(system), system_count: 1, actions: ["update"],
      }));
      const rels = bars.map((b, i) => rel(`dev-${i}`, { downstream: b.name, downstream_id: b.id, downstream_label: b.label }));
      const many = Array.from({ length: 12 }, (_, i) => rel(`other-${i}`, { downstream_label: "Wall Plate" }));
      const q = await mount({ rels: { relationships: [...rels, ...many] }, unmatched: inbox(annex), components: [...components, ...bars] });
      expect(flat(row(q, rels[0]!))).toMatch(/^Observes Conferencing Bar ?· ?Boardroom A/);
      expect(flat(row(q, rels[1]!))).toMatch(/^Observes Conferencing Bar ?· ?Annex/);
      fireEvent.click(q.getByRole("button", { name: "Relate zr-annex-1" }));
      const options = [...q.getByRole("combobox").querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("Conferencing Bar · Annex");
      expect(options).toContain("Conferencing Bar · Boardroom A");
      fireEvent.input(q.getByRole("searchbox"), { target: { value: "boardroom" } });
      expect(q.queryByTestId(`relationship-${rels[1]!.id}`)).toBeNull();
      expect(row(q, rels[0]!)).toBeTruthy();
    });

    it("adds the name in the picker where a label and its system both repeat, as two sites' Huddle 1 do", async () => {
      const huddles = ["hq", "regional"].map((site) => ({ ...systems[0]!, id: uuidFor(`${site}-huddle`), name: `${site}-huddle`, label: "Huddle 1" }));
      const bars: Comp[] = huddles.map((s) => ({
        id: uuidFor(`bar-${s.name}`), name: `bar-${s.name}`, label: "Conferencing Bar", system: s.name, system_id: s.id, system_count: 1, actions: ["update"],
      }));
      const q = await mount({ unmatched: inbox(annex), systems: [...systems, ...huddles], components: [...components, ...bars] });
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
      expect(within(q.getByTestId("relationships")).getByRole("link", { name: "Panel 1" }).getAttribute("href")).toBe(`/components/${uuidFor("panel-1")}`);
    });

    it("shows an unmatched record with its count, last heard and the keys it carried, and no empty Unmatched when there are none", async () => {
      const q = await mount({ rels: bound, unmatched: inbox(annex) });
      const unmatched = q.getByTestId("unmatched-ucc-room-id-zr-annex-1");
      expect(flat(unmatched)).toContain("heard 12 times");
      expect(flat(unmatched)).toContain("last 40s ago");
      expect(within(unmatched).getByText("participant-count")).toBeTruthy();
      cleanup();
      const wide = await mount({ rels: bound, unmatched: inbox({ ...annex, keys_carried: ["a", "b", "c", "d", "e", "f"] }) });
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
        const u = q.getByTestId("unmatched-ucc-device-id-dev-9");
        expect(flat(u)).toContain(reason);
        expect(within(u).getByText("SN-4BE6B5B0E6").className).toContain("whitespace-nowrap");
      });

      it("finds an unmatched thing by its serial number", async () => {
        const many = Array.from({ length: 13 }, (_, i) => ({ ...annex, value: `zr-${i}` }));
        const q = await mount({ rels: bound, unmatched: inbox(codec9, ...many) });
        fireEvent.input(q.getByLabelText("Filter relationships"), { target: { value: "sn1" } });
        expect(q.getByTestId("unmatched-ucc-device-id-dev-9")).toBeTruthy();
        expect(q.queryByTestId("unmatched-ucc-room-id-zr-3")).toBeNull();
      });

      const matched = (over: object = {}, r: Partial<Relationship> = {}) =>
        rel("dev-42", { by: "match", last_reported_at: ago(5), ...r, match: { outcome: "matched", found: 1, candidates: [], differs_from_link: false, field: "Serial number", ...over } } as Partial<Relationship>);

      it("says a link was made by the driver's match, and by which field", async () => {
        const r = matched();
        const q = await mount({ rels: { relationships: [r, rel("dev-43")] } });
        expect(flat(row(q, r))).not.toMatch(/match/i);
        fireEvent.keyDown(document.body, { key: "Tab" });
        within(row(q, r)).getByRole("link").focus();
        expect((await screen.findByRole("tooltip")).textContent).toContain("Linked by the driver's match, on serial number");
        within(row(q, rel("dev-43"))).getByRole("link").focus();
        await waitFor(() => expect(screen.getByRole("tooltip").textContent).toContain("dev-43"));
        expect(screen.getByRole("tooltip").textContent).not.toMatch(/match/i);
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
        fireEvent.click(within(row(q, r)).getByRole("button", { name: /^End/ }));
        await waitFor(() => expect(asked).toHaveBeenCalledWith(expect.stringContaining("The driver's match will not link it to codec-1 again")));
      });
    });

    it("shows a service whose records are all unmatched", async () => {
      const q = await mount({ unmatched: inbox(annex) });
      expect(q.getByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeTruthy();
      expect(q.container.textContent).toContain("0 observed · 1 unmatched");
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
      await waitFor(() => expect(flat(row(q, annexRel))).toContain("Observes Annex"));
      expect(q.queryByTestId("unmatched-ucc-room-id-zr-annex-1")).toBeNull();
    });

    it("shows a refusal in plain words and keeps the row where it was", async () => {
      const q = await mount({
        rels: bound,
        unmatched: inbox(annex),
        routes: { [MAKE]: () => reply({ status: 403, title: "Forbidden", detail: "Ask for system:update over the system." }, 403) },
      });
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
      fireEvent.click(q.getByRole("button", { name: "End: Observes Boardroom A" }));
      expect(asked).toHaveBeenCalled();
      expect(asked.mock.calls[0]![0]).toContain("from Unmatched on ucc-platform's page");
      await waitFor(() => expect(del).toBe(`/relationships/${boardroom.id}`));
      await waitFor(() => expect(q.getByTestId("unmatched-ucc-room-id-zr-boardroom-a")).toBeTruthy());
      expect(q.queryByTestId(`relationship-${boardroom.id}`)).toBeNull();
    });

    it("does nothing when the end is not confirmed", async () => {
      answerConfirms(false);
      const q = await mount({ rels: bound });
      const reads = q.server.calls.length;
      fireEvent.click(q.getByRole("button", { name: "End: Observes Boardroom A" }));
      await q.server.settle();
      expect(q.server.calls.length).toBe(reads);
    });

    it("says one already gone in its own words, and reads the lists again", async () => {
      answerConfirms(true);
      const q = await mount({
        rels: bound,
        routes: { [END]: () => reply({ status: 404, title: "Not Found", detail: "relationship not found" }, 404) },
      });
      fireEvent.click(q.getByRole("button", { name: "End: Observes Boardroom A" }));
      expect((await q.findByRole("alert")).textContent).toContain("This relationship is already gone, or its other end is outside what you can see.");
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
        fireEvent.click(q.getByRole("button", { name: "Manage Panel 1" }));
        await waitFor(() => expect(made).toBeTruthy());
        expect(made!.body).toEqual({ type: "management", upstream: PLATFORM, key: "ucc-device-id", value: "dev-42", downstream_kind: "component", downstream: uuidFor("panel-1") });
        await waitFor(() => expect(flat(row(q, panelMgd))).toContain("Manages Panel 1"));
        // Both facts now: no second Manage button.
        expect(q.queryByRole("button", { name: /^Manage/ })).toBeNull();
        expect(q.container.textContent).toContain("1 observed · 1 managed");
      });

      it("shows the server's refusal on the panel", async () => {
        const q = await mount({
          rels: { relationships: [panelObs] },
          routes: { [MAKE]: () => reply({ status: 409, title: "Conflict", detail: "something is already managed under this ID" }, 409) },
        });
        fireEvent.click(q.getByRole("button", { name: "Manage Panel 1" }));
        expect((await q.findByRole("alert")).textContent).toContain("Panel 1: something is already managed under this ID");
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

      it("shows the first 10 under each heading and 25 unmatched, then more on request, and counts them all", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        const panel = q.getByTestId("relationships");
        expect(panel.querySelectorAll("li[data-testid^=relationship-]").length).toBe(10);
        expect(q.container.textContent).toContain("60 observed · 40 unmatched");
        expect(within(q.getByTestId("unmatched-records")).getAllByText(/^zr-lost-/).length).toBe(25);
        fireEvent.click(q.getByRole("button", { name: "Show 25 more of 50" }));
        expect(panel.querySelectorAll("li[data-testid^=relationship-]").length).toBe(35);
        fireEvent.click(q.getByRole("button", { name: "Show 25 more" }));
        expect(panel.querySelectorAll("li[data-testid^=relationship-]").length).toBe(60);
        // The rows are all there; the unmatched list still has its own button.
        expect(q.getAllByRole("button", { name: /^Show \d+ more/ }).length).toBe(1);
        fireEvent.click(q.getByRole("button", { name: "Show 15 more" }));
        expect(within(q.getByTestId("unmatched-records")).getAllByText(/^zr-lost-/).length).toBe(40);
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
      });

      it("keeps the components in sight below many systems, and opens one list without the other", async () => {
        const codecs = Array.from({ length: 12 }, (_, i) => rel(`dev-${i + 10}`, { downstream: `codec-${i + 10}`, downstream_id: uuidFor(`codec-${i + 10}`), downstream_label: `Codec ${i + 10}` }));
        const q = await mount({ rels: { relationships: [...many, ...codecs] }, systems: manySystems });
        const count = (name: string) => q.getByRole("list", { name }).querySelectorAll("li[data-testid^=relationship-]").length;
        expect([count("Systems"), count("Components")]).toEqual([10, 10]);
        fireEvent.click(q.getByRole("button", { name: "Show 2 more" }));
        expect([count("Systems"), count("Components")]).toEqual([10, 12]);
        // The filter covers both, and a heading with no match goes.
        fireEvent.input(q.getByLabelText("Filter relationships"), { target: { value: "codec 1" } });
        expect(q.queryByRole("list", { name: "Systems" })).toBeNull();
        expect(q.getByText("Components (10)")).toBeTruthy();
      });

      it("filters both lists by the record or the name, and says when nothing matches", async () => {
        const q = await mount({ rels: { relationships: many }, unmatched: inbox(...lost), systems: manySystems });
        const filter = q.getByLabelText("Filter relationships") as HTMLInputElement;
        fireEvent.input(filter, { target: { value: "zr-room-060" } });
        expect(q.getByTestId("relationships").querySelectorAll("li[data-testid^=relationship-]").length).toBe(1);
        expect(q.queryByTestId("unmatched-ucc-room-id-zr-lost-001")).toBeNull();
        fireEvent.input(filter, { target: { value: "room 7" } });
        expect(flat(q.getByTestId("relationships"))).toContain("Observes Room 7");
        fireEvent.input(filter, { target: { value: "no such thing" } });
        expect(q.container.textContent).toContain("No relationship matches.");
      });

      it("takes no filter when the lists are short", async () => {
        const q = await mount({ rels: { relationships: many.slice(0, 5) }, unmatched: inbox(annex), systems: manySystems });
        expect(q.queryByLabelText("Filter relationships")).toBeNull();
        expect(q.queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
      });
    });

    it("ties the Relate button to its picker by an id that survives a value with spaces", async () => {
      const q = await mount({ unmatched: inbox({ ...annex, value: "zr room 1" }) });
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

  describe("read only", () => {
    it("shows every row and offers no way to make or end one to a caller who cannot update this page", async () => {
      const boardroom = onSystem("zr-boardroom-a", "boardroom-a", "Boardroom A");
      const panel = rel("dev-42", { downstream: "panel-1", downstream_id: uuidFor("panel-1") });
      const q = await mount({ canUpdate: false, rels: { relationships: [boardroom, panel] }, unmatched: inbox(annex) });
      expect(flat(row(q, boardroom))).toContain("Observes Boardroom A");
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
      await waitFor(() => expect(flat(q.getByTestId("relationships"))).toContain("Observed by UCC Platform"));
      expect(q.queryByRole("alert")).toBeNull();
    });
  });
});

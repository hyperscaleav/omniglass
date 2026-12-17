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

    it("shows a relationship of any other type on its own row", async () => {
      const power = rel("x", { type: "power", key: undefined, value: undefined, upstream_verb: "powers", downstream_verb: "powered by", upstream_instance: "3", upstream_row: "outlet" });
      const q = await mount({ id: CODEC, rels: { relationships: [observed, power] } });
      expect(q.container.querySelectorAll("li[data-testid^=relationship-]").length).toBe(2);
      expect(flat(row(q, power))).toContain("Powered by UCC Platform on outlet 3");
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

  // The types a component relies on its upstream by (#3634): what powers it,
  // what it is connected through, what hosts it and what sends it a signal.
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

    it("reads a display powered through an outlet and a camera connected through a port, in the catalog's words", async () => {
      const power = poweredBy("3");
      const link = connectedThrough("ge2");
      const q = await mountBar([power, link]);
      expect(flat(row(q, power))).toMatch(/^Powered by Power conditioner on outlet 3/);
      expect(flat(row(q, link))).toMatch(/^Connected through Core switch on port ge2/);
      expect(within(row(q, power)).getByRole("link", { name: "Power conditioner" }).getAttribute("href")).toBe(`/components/${PDU}`);
    });

    it("reads the same facts from the other side on the PDU's page, outlets in order", async () => {
      const out = (n: string, down: [string, string]) => of("power", ["power-1", PDU], down, { upstream_instance: n, upstream_row: "outlet" });
      const ten = out("10", ["panel-1", PANEL]);
      const three = out("3", ["bar-a", BAR]);
      const q = await mount({ id: PDU, components: people, rels: { relationships: [ten, three] } });
      const lines = [...q.getByTestId("relationships-components").querySelectorAll("li")].map(flat);
      expect(lines[0]).toMatch(/^Powers Video bar A on outlet 3/);
      expect(lines[1]).toMatch(/^Powers Touch panel on outlet 10/);
    });

    it("holds a PDU's many outlets under Components, ten first, with a button of its own for the rest", async () => {
      const many = Array.from({ length: 14 }, (_, i) => of("power", ["power-1", PDU], [`bar-${i}`, uuidFor(`bar-${i}`)], { upstream_instance: String(i + 1), upstream_row: "outlet" }));
      const q = await mount({ id: PDU, components: people, rels: { relationships: many } });
      expect([...q.getByTestId("relationships").querySelectorAll(".eyebrow")].map((e) => e.textContent)).toEqual(["Relationships", "Components (14)"]);
      expect(q.getByTestId("relationships-components").querySelectorAll("li").length).toBe(10);
      fireEvent.click(q.getByRole("button", { name: "Show 4 more" }));
      expect(q.getByTestId("relationships-components").querySelectorAll("li").length).toBe(14);
    });

    it("puts what it relies on first with no heading, then a heading for the components, and a group with no rows takes no space", async () => {
      const q = await mountBar([hostsPanel(), poweredBy()]);
      const panel = q.getByTestId("relationships");
      const headings = [...panel.querySelectorAll(".eyebrow")].map((e) => e.textContent);
      expect(headings).toEqual(["Relationships", "Components (1)"]);
      expect(flat(q.getByTestId("relationships-upstream"))).toContain("Powered by Power conditioner");
      expect(flat(q.getByTestId("relationships-components"))).toContain("Hosts Touch panel");
      cleanup();
      const alone = await mountBar([poweredBy()]);
      expect([...alone.getByTestId("relationships").querySelectorAll(".eyebrow")].map((e) => e.textContent)).toEqual(["Relationships"]);
      expect(alone.queryByTestId("relationships-components")).toBeNull();
    });

    it("leaves the counts to the headings on a page that is not a service", async () => {
      const q = await mountBar([poweredBy(), connectedThrough(), hostsPanel()]);
      expect(q.container.textContent).not.toMatch(/\d+ upstream|\d+ downstream/);
      expect(q.container.textContent).toContain("Components (1)");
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

    it("marks a port its switch reports down and an outlet its PDU reports off, and nothing for one that is on", async () => {
      const down = connectedThrough("ge2", { upstream_state: "down", upstream_off: true });
      const off = poweredBy("3", { upstream_state: "off", upstream_off: true });
      const fine = poweredBy("4", { upstream_state: "on" });
      const up = connectedThrough("ge1", { upstream_state: "up" });
      const q = await mountBar([down, off, fine, up]);
      expect(within(row(q, down)).getByTestId("relationship-mark").textContent).toBe("port ge2 down");
      expect(within(row(q, off)).getByTestId("relationship-mark").textContent).toBe("outlet 3 off");
      expect(within(row(q, fine)).queryByTestId("relationship-mark")).toBeNull();
      expect(within(row(q, up)).queryByTestId("relationship-mark")).toBeNull();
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

    it("says not reported yet for an outlet its PDU never listed, and missing since for one that went", async () => {
      const never = poweredBy("9", { presence: "never_reported" });
      const gone = connectedThrough("ge5", { presence: "missing", missing_since: ago(300) });
      const live = poweredBy("1", { presence: "live" });
      const q = await mountBar([never, gone, live]);
      expect(flat(row(q, never))).toContain("not reported yet");
      expect(flat(row(q, gone))).toContain("missing 5m");
      expect(flat(row(q, live))).not.toMatch(/reported|missing/);
    });

    it("names the row of the downstream too", async () => {
      const two = poweredBy("3", { downstream_instance: "2", downstream_row: "supply" });
      const q = await mountBar([two]);
      expect(flat(row(q, two))).toContain("Powered by Power conditioner on outlet 3, supply 2");
    });

    it("marks the upstream that is holding this component right now", async () => {
      const q = await mountBar([poweredBy()], { holdBy: PDU });
      expect(within(q.getByTestId("relationships-upstream")).getByTestId("relationship-holding")).toBeTruthy();
    });

    it("names a holder further up the chain that is not a direct upstream", async () => {
      const q = await mountBar([connectedThrough()], { holdBy: CORE });
      expect(within(q.getByTestId("relationships-upstream")).queryByTestId("relationship-holding")).toBeNull();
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

    it("lists every row to a viewer and offers no add, no end", async () => {
      const q = await mountBar([poweredBy(), hostsPanel()], { canUpdate: false });
      expect(q.getByText(/Powered by/)).toBeTruthy();
      expect(q.queryByRole("button", { name: /^(Add upstream|End)/ })).toBeNull();
    });

    describe("ending one", () => {
      it("asks first, says what it stops explaining, and the list loses the row", async () => {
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
        fireEvent.click(q.getByRole("button", { name: "End: Powered by Power conditioner on outlet 3" }));
        await waitFor(() => expect(q.server.callsTo("DELETE", `/relationships/${power.id}`)).toHaveLength(1));
        expect(asked.mock.calls[0]![0]).toContain('End "Powered by Power conditioner on outlet 3"?');
        expect(asked.mock.calls[0]![0]).toContain("Power conditioner stopping no longer explains or holds Video bar A");
        await waitFor(() => expect(q.queryByTestId(`relationship-${power.id}`)).toBeNull());
      });

      it("ends nothing when the confirm is cancelled", async () => {
        answerConfirms(false);
        const q = await mountBar([poweredBy()]);
        fireEvent.click(q.getByRole("button", { name: /^End: Powered by/ }));
        await q.server.settle();
        expect(q.server.calls.filter((c) => c.method !== "GET")).toHaveLength(0);
      });

      it("shows a refusal in place and keeps the row", async () => {
        answerConfirms(true);
        const q = await mountBar([poweredBy()], { routes: { [END]: () => reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403) } });
        fireEvent.click(q.getByRole("button", { name: /^End: Powered by/ }));
        expect((await q.findByRole("alert")).textContent).toContain("Not allowed: outside your component:update scope");
        expect(q.getByText(/Powered by/)).toBeTruthy();
      });

      it("asks only read on the upstream of a host or a signal, and update on both for a power", async () => {
        const host = of("host", ["power-1", PDU], ["bar-a", BAR]);
        const power = poweredBy();
        const readOnlyUpstream = people.map((c) => (c.id === PDU ? { ...c, actions: ["read"] } : c));
        const q = await mountBar([host, power], { components: readOnlyUpstream });
        expect(q.getByRole("button", { name: /^End: Runs on/ })).toBeTruthy();
        expect(q.queryByRole("button", { name: /^End: Powered by/ })).toBeNull();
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

      it("makes a power relationship with its outlet, and the list gains the row", async () => {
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
        await waitFor(() => expect(flat(row(q, made))).toContain("Powered by Power conditioner on outlet 4"));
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
        // Proposed is not recorded: the upstream list still holds the PDU alone.
        expect(within(q.getByTestId("relationships-upstream")).queryByText(/Core switch/)).toBeNull();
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
        expect(flat(row(q, recorded))).toContain("Connected through Core switch on port ge1");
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
        expect(within(q.getByTestId("relationships-upstream")).queryByText(/Core switch/)).toBeNull();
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
      expect(flat(row(q, boardroom))).toContain("Observes Boardroom A");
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
      await waitFor(() => expect(flat(q.getByTestId("relationships"))).toContain("Observed by UCC Platform"));
      expect(q.queryByRole("alert")).toBeNull();
    });
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { uuidFor } from "../lib/testids";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";
import { createSignal } from "solid-js";
import TimelineOverlay from "./TimelineOverlay";
import TimeseriesChart from "./TimeseriesChart";
import { CursorProvider, createCursor } from "../lib/cursor";
import type { TimeRange } from "../lib/time_range";
import { ago as agoMs, freezeClock, FROZEN_NOW } from "../testing/clock";
import { marked } from "../testing/server";

// The overlay timeline (#2425): one component's or system's history on one
// axis, read over the page's range. Tested on its own against the real reads,
// fetch stubbed at the wire.
// A lane opens on the owner's starred keys (#3161); these tests star the keys
// whose lanes they read.
const starred = { properties: [] as string[], metrics: [] as string[] };
// The owner's starred keys, as the page hands them to the overlay (#3161).
const starredProp = () => [...starred.properties.map((key) => ({ key, lane: "property" as const })), ...starred.metrics.map((key) => ({ key, lane: "metric" as const }))];
beforeEach(() => {
  firstRecorded = undefined;
  starred.properties = ["endpoint-reachable", "power"];
  starred.metrics = [];
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const MIN = 60_000;
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const now = FROZEN_NOW;
const ago = (m: number) => agoMs(m * MIN);

type Read = { path: string; search: URLSearchParams; body?: { bindings: { primitive: string; from?: string; to?: string; keys?: string[] }[] } };

// When the stubbed component's health was first recorded; unset reads as long ago.
let firstRecorded: string | undefined;
function stub(reads: Read[], permissions: string[] = ["*:*"], fleet: string[] = permissions, lost = new Set<string>()) {
  const json = (b: unknown) => new Response(JSON.stringify(marked(b)), { status: 200, headers: { "content-type": "application/json" } });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const req = input instanceof Request ? input : new Request(String(input));
      const u = new URL(req.url);
      const path = u.pathname.replace(/^\/api\/v1/, "");
      const body = req.method === "POST" ? await req.clone().json() : undefined;
      reads.push({ path, search: u.searchParams, body });
      if (lost.has(path)) return new Response(JSON.stringify({ status: 502, title: "Bad Gateway" }), { status: 502, headers: { "content-type": "application/problem+json" } });
      if (path === "/components/disp/health")
        return json({ owner: "disp", owner_kind: "component", health: "healthy", carried_in: "healthy", first_recorded_at: firstRecorded, slots: [], systems: [], transitions: [{ ts: ago(40), health: "outage" }, { ts: ago(26), health: "healthy" }] });
      if (path === "/components/disp/alarms")
        return json({
          component: "disp",
          health: "healthy",
          alarms: [
            { id: "a1", owner_kind: "component", component: "disp", component_id: "disp", severity: "high", message: "Reachability lost", raised_by_rule: "reachability-lost", raised_by_rule_id: uuidFor("tl-rule-1"), raised_at: ago(40), cleared_at: ago(26), acknowledged: false, active: false, dedup_key: "k" },
          ],
        });
      if (path === "/components/disp/commands")
        return json({ commands: [{ id: 7, command_type: "power", component: "disp", component_id: "disp", status: "settled", phase: "settled", issued_at: ago(30), deadline: ago(29), delivery_count: 1 }] });
      if (path === "/components/disp/alarms/a1:timeline") return json({ entries: [{ at: ago(40), kind: "audit", what: "raised" }] });
      if (path === "/auth/me") return json({ user: { id: "u-dev", kind: "person" }, person: { username: "dev" }, grants: [], permissions, fleet_permissions: fleet });
      if (path === "/event-rules") return json({ event_rules: [{ id: uuidFor("tl-rule-1"), name: "reachability-lost", sample_lane: "property", sample_key: "endpoint-reachable" }] });
      if (path === "/components/disp/properties") return json({ properties: [{ property_type_name: "power", property_type_id: "p", data_type: "string", from_contract: true, is_set: false, required: false }] });
      if (path === "/property-types") return json({ properties: [{ name: "power", data_type: "string", validation: { enum: ["off", "on"] } }] });
      if (path === "/components/disp/metrics") return json({ metrics: [] });
      if (path === "/severity-levels") return json({ severity_levels: [{ name: "high", label: "High", color: "red", rank: 4, outage: true }] });
      if (path === "/views:run") {
        const b = body!.bindings[0];
        const result = { covered_from: ago(10000), cursor: "b.1", entities: [], from: b.from, to: b.to } as Record<string, unknown>;
        if (b.primitive === "event") result.events = [{ id: 1, entity: "disp", key: "power-changed", message: "power off", origin: "caught", ts: ago(41), managed_by: { name: "meetings-cloud", label: "UCC Platform", id: uuidFor("tl-svc") } }];
        if (b.primitive === "log") result.logs = [
            { id: 2, entity: "disp", message: "link down", severity: "error", ts: ago(39) },
            // A device clock hours behind: read by arrival, so it sits at its arrival.
            { id: 3, entity: "disp", message: "ntp drift", severity: "warning", ts: ago(500), received_at: ago(20) },
          ];
        const series: Record<string, unknown> = {
          power: { entity: "disp", key: "power", instance: "", carried_in: "on", points: [{ ts: ago(41), value: "off" }, { ts: ago(28), value: "on" }] },
          "endpoint-reachable": { entity: "disp", key: "endpoint-reachable", instance: "snmp", carried_in: "up", points: [{ ts: ago(40), value: "down" }, { ts: ago(26), value: "up" }] },
        };
        if (b.primitive === "property") result.property = (b.keys ?? []).map((k: string) => series[k]).filter(Boolean);
        return json({ cursor: "b.1", now: new Date(now).toISOString(), results: [result] });
      }
      return json({});
    }),
  );
}

function mount(range: () => TimeRange, extra?: () => unknown) {
  const cursor = createCursor();
  render(() => (
    <CursorProvider cursor={cursor}>
      <TimelineOverlay starred={starredProp()} kind="components" id="disp" range={range()} />
      {extra?.() as never}
    </CursorProvider>
  ));
  return cursor;
}

const hour: TimeRange = { kind: "preset", preset: "1h" };

describe("TimelineOverlay", () => {
  it("draws a raised-then-cleared alarm whose hover gives raised at, cleared at and how long, over the degraded health", async () => {
    stub([]);
    mount(() => hour);
    const span = await screen.findByTestId("timeline-alarm-span");
    const tip = span.getAttribute("aria-label")!;
    expect(tip).toMatch(/raised .*cleared .*raised for 14m/);
    expect(tip).toContain("reachability-lost");
    fireEvent.mouseEnter(span);
    expect(screen.getByTestId("timeline-readout").textContent).toContain("raised for 14m");
    // The health lane holds the outage the alarm made, between two healthy stretches.
    const health = screen.getByTestId("timeline-health-row");
    const titles = [...health.querySelectorAll("title")].map((t) => t.textContent);
    expect(titles.some((t) => t?.startsWith("outage from") && t.includes("held 14m"))).toBe(true);
    expect(titles.filter((t) => t?.startsWith("healthy")).length).toBe(2);
  });

  it("lays the command, the event, the log line and the watched property on the same axis", async () => {
    stub([]);
    mount(() => hour);
    await waitFor(() => expect(screen.getByTestId("timeline-commands-row").querySelector("[role=button]")).toBeTruthy());
    expect(screen.getByTestId("timeline-commands-row").querySelector("[role=button]")!.getAttribute("aria-label")).toContain("power on disp · settled");
    await waitFor(() => expect(screen.getByTestId("timeline-events-row").querySelector("[role=button]")?.getAttribute("aria-label")).toContain("power off"));
    await waitFor(() => expect(screen.getByTestId("timeline-logs-row").querySelectorAll("[role=button]")).toHaveLength(2));
    const logs = [...screen.getByTestId("timeline-logs-row").querySelectorAll("[role=button]")].map((b) => b.getAttribute("aria-label"));
    expect(logs[0]).toContain("link down");
    expect(logs[1]).toMatch(/ntp drift · .*, arrived /);
    // The alarming rule watches endpoint-reachable (no declared property, but
    // read all the same), and power changed: both are shown unasked.
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(2));
    const [reach, power] = screen.getAllByTestId("timeline-property-row");
    expect(reach.textContent).toContain("endpoint-reachable [snmp]");
    expect([...reach.querySelectorAll("title")].map((t) => t.textContent?.split(" ")[0])).toEqual(["up", "down", "up"]);
    expect([...power.querySelectorAll("title")].map((t) => t.textContent?.split(" ")[0])).toEqual(["on", "off", "on"]);
  });

  // #3098: a value has one colour everywhere. The Properties lane draws a band
  // in lib/state_palette: a declared value at its place in the catalog's values,
  // an undeclared key's values alphabetically, never the old alternating grey.
  it("draws the Properties lane's bands in the state palette, a value one colour in every row", async () => {
    stub([]);
    mount(() => hour);
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(2));
    const fills = (row: HTMLElement) => [...row.querySelectorAll("rect")].map((r) => (r as unknown as SVGElement).style.fill).filter(Boolean);
    const [reach, power] = screen.getAllByTestId("timeline-property-row");
    // power: a plain colour for each value, on as much as off.
    await waitFor(() => expect(fills(power)).toEqual(["var(--og-fill-2)", "var(--og-fill-1)", "var(--og-fill-2)"]));
    // endpoint-reachable: up is green and down red.
    expect(fills(reach)).toEqual(["var(--og-fill-up)", "var(--og-fill-down)", "var(--og-fill-up)"]);
  });

  // A hairline drawn as a stroke covers half a unit of each side, so a
  // narrow stretch showed none of its own colour.
  it("parts its bands without painting over one", async () => {
    stub([]);
    mount(() => hour);
    const health = await screen.findByTestId("timeline-health-row");
    await waitFor(() => expect(health.querySelectorAll("rect").length).toBeGreaterThan(0));
    for (const rect of health.querySelectorAll("rect")) expect((rect as SVGElement).style.stroke).toBe("");
  });

  it("names the managing component an event came through where the event opens, linked to it (#3739)", async () => {
    stub([]);
    mount(() => hour);
    await waitFor(() => expect(screen.getByTestId("timeline-events-row").querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(screen.getByTestId("timeline-events-row").querySelector("[role=button]")!);
    const link = await screen.findByRole("link", { name: /UCC Platform/ });
    expect(screen.getByTestId("timeline-detail").textContent).toContain("managed by UCC Platform");
    expect(link.getAttribute("href")).toMatch(new RegExp(`/components/${uuidFor("tl-svc")}\\?tab=relationships$`));
    expect(screen.getByTestId("timeline-detail").textContent).not.toContain("meetings-cloud");
  });

  it("opens a command's arc and an alarm's history from their marks", async () => {
    stub([]);
    mount(() => hour);
    await waitFor(() => expect(screen.getByTestId("timeline-commands-row").querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(screen.getByTestId("timeline-commands-row").querySelector("[role=button]")!);
    fireEvent.click(screen.getByRole("button", { name: /^Details of .* command 7$/ }));
    expect(screen.getByRole("link", { name: "Link to this command" }).getAttribute("href")).toBe("/components/disp?tab=timeline&command=7");
    fireEvent.click(screen.getByTestId("timeline-alarm-span"));
    await waitFor(() => expect(screen.getByTestId("timeline-detail").textContent).toContain("raised"));
  });

  it("crosses every lane with the shared cursor, and the metric charts beside it", async () => {
    stub([]);
    const cursor = mount(
      () => hour,
      () => <TimeseriesChart samples={[{ ts: ago(30), value: 1 }, { ts: ago(10), value: 2 }]} now={now} windowMs={60 * MIN} />,
    );
    await screen.findByTestId("timeline-alarm-span");
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(2));
    cursor.set(now - 33 * MIN);
    await waitFor(() => expect(screen.getAllByTestId("timeline-cursor").length).toBeGreaterThanOrEqual(5));
    expect(screen.getByTestId("cursor-line")).toBeTruthy();
    expect(screen.getByTestId("timeline-readout").dataset.at).toBe("cursor");
    const readout = screen.getByTestId("timeline-readout").textContent!;
    expect(readout).toContain("health outage");
    expect(readout).toContain("reachability-lost raised for 14m");
    expect(readout).toContain("power off");
  });

  // #3573: the blank before an owner's first record is "before recording".
  it("shades the time before the first record, marks it, and says so under the cursor", async () => {
    firstRecorded = ago(30);
    stub([]);
    const cursor = mount(() => hour);
    const bands = await screen.findAllByTestId("timeline-history-band");
    // Every lane shows it, from the window's start to the first record (a third of the way in).
    expect(bands.length).toBeGreaterThan(1);
    // The hour ends a minute past now, so it starts 59m back: 29m of it is before the first record.
    expect(bands[0].getAttribute("width")).toBe(String((640 * 29) / 60));
    // The start time shows on hover of the band, not as page text.
    expect(bands[0].querySelector("title")?.textContent).toMatch(/^History begins /);
    expect(screen.queryByTestId("timeline-history-begins")).toBeNull();
    cursor.set(now - 50 * MIN);
    await waitFor(() => expect(screen.getByTestId("timeline-readout").textContent).toContain("before this component's history began"));
    expect(screen.getByTestId("timeline-readout").textContent).not.toContain("no alarm raised");
    cursor.set(now - 10 * MIN);
    await waitFor(() => expect(screen.getByTestId("timeline-readout").textContent).not.toContain("history began"));
  });

  it("draws no band when the range starts after the first record", async () => {
    firstRecorded = ago(90);
    stub([]);
    mount(() => hour);
    await screen.findByTestId("timeline-alarm-span");
    expect(screen.queryByTestId("timeline-history-band")).toBeNull();
  });

  it("reads a preset through now, so what happened seconds ago is on it", async () => {
    const reads: Read[] = [];
    stub(reads);
    // The window ends at the next whole minute after now; on the exact minute, the one after.
    const opened = FROZEN_NOW + 60_000;
    mount(() => hour);
    await waitFor(() => expect(reads.some((r) => r.path === "/components/disp/commands")).toBe(true));
    for (const r of reads.filter((r) => r.path === "/components/disp/commands" || r.path === "/components/disp/health")) {
      expect(Date.parse(r.search.get("until") ?? "")).toBe(opened);
    }
    for (const r of reads.filter((r) => r.body?.bindings[0].to)) {
      expect(Date.parse(r.body!.bindings[0].to!)).toBe(opened);
    }
  });

  it("re-reads every lane when the page's range changes", async () => {
    const reads: Read[] = [];
    stub(reads);
    const [range, setRange] = createSignal<TimeRange>(hour);
    mount(range);
    await screen.findByTestId("timeline-alarm-span");
    const from = Date.UTC(2026, 10, 1);
    const to = Date.UTC(2026, 10, 2);
    reads.length = 0;
    // The lanes keep what they hold while a new range reads, never blanking.
    setRange({ kind: "preset", preset: "6h" });
    expect(screen.queryByTestId("timeline-alarm-span")).toBeTruthy();
    reads.length = 0;
    setRange({ kind: "absolute", from, to });
    const since = new Date(from).toISOString();
    await waitFor(() => {
      for (const p of ["/components/disp/health", "/components/disp/alarms", "/components/disp/commands"]) {
        expect(reads.some((r) => r.path === p && r.search.get("since") === since)).toBe(true);
      }
      for (const prim of ["event", "log", "property"]) {
        expect(reads.some((r) => r.body?.bindings[0].primitive === prim && r.body.bindings[0].from === since)).toBe(true);
      }
    });
  });

  it("leaves the views-backed lanes unread, and says why, for a caller without view:read", async () => {
    const reads: Read[] = [];
    stub(reads, ["component:read"]);
    mount(() => hour);
    await screen.findByTestId("timeline-alarm-span");
    await waitFor(() => expect(screen.getByTestId("timeline-events-row").textContent).toContain("needs view:read"));
    expect(screen.getByTestId("timeline-logs-row").textContent).toContain("needs view:read");
    expect(reads.some((r) => r.path === "/views:run")).toBe(false);
  });
});

// Members that could not be read are not no members (#4484).
describe("TimelineOverlay, when a system's members could not load", () => {
  it("says a lane could not be read, counts no members, and Retry reads them again", async () => {
    const lost = new Set(["/systems/room/members"]);
    const reads: Read[] = [];
    stub(reads, ["*:*"], ["*:*"], lost);
    render(() => (
      <CursorProvider cursor={createCursor()}>
        <TimelineOverlay starred={[]} kind="systems" id="room" range={hour} />
      </CursorProvider>
    ));
    await screen.findByText("Some lanes could not be read.");
    expect(document.body.textContent).not.toMatch(/Members\s*0/);
    lost.clear();
    const before = reads.filter((r) => r.path === "/systems/room/members").length;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByText("Some lanes could not be read.")).toBeNull());
    expect(reads.filter((r) => r.path === "/systems/room/members").length).toBeGreaterThan(before);
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "../testing/render";
import TimelineOverlay from "./TimelineOverlay";
import { CursorProvider, createCursor } from "../lib/cursor";
import type { TimeRange } from "../lib/time_range";
import { uuidFor } from "../lib/testids";
import { ago as agoMs, freezeClock, FROZEN_NOW } from "../testing/clock";
import { marked } from "../testing/server";

// The Timeline as the one time-ordered home (#3096, #2929): the overlay is all
// of it. Lanes read the catalog's labels, a lane group with nothing in range
// folds to its header and count, the teaching line is an InfoTip, a command's
// mark opens its quiet row, and a system's member health folds into a group.
// A lane opens on the owner's starred keys (#3161); these tests star the keys
// whose lanes they read.
const starred = { properties: [] as string[], metrics: [] as string[] };
// The owner's starred keys, as the page hands them to the overlay (#3161).
const starredProp = () => [...starred.properties.map((key) => ({ key, lane: "property" as const })), ...starred.metrics.map((key) => ({ key, lane: "metric" as const }))];
beforeEach(() => {
  starred.properties = ["signal-state"];
  starred.metrics = ["packet-loss"];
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
const hour: TimeRange = { kind: "preset", preset: "1h" };
const ruleMetric = uuidFor("lane-rule-m");

type Opts = { permissions?: string[]; fleet?: string[]; commands?: unknown[]; events?: unknown[]; members?: boolean; firstRecorded?: Record<string, string> };

function stub(o: Opts = {}) {
  const json = (b: unknown) => new Response(JSON.stringify(marked(b)), { status: 200, headers: { "content-type": "application/json" } });
  const health = { owner: "x", owner_kind: "component", health: "healthy", carried_in: "healthy", slots: [], systems: [], transitions: [] };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const req = input instanceof Request ? input : new Request(String(input));
      const u = new URL(req.url);
      const path = u.pathname.replace(/^\/api\/v1/, "");
      const body = req.method === "POST" ? await req.clone().json() : undefined;
      if (path.endsWith("/health")) {
        const owner = path.split("/")[2];
        return json({ ...health, first_recorded_at: o.firstRecorded?.[owner] });
      }
      if (path === "/components/disp/alarms")
        return json({
          component: "disp",
          health: "healthy",
          alarms: [{ id: "a2", owner_kind: "component", component: "disp", component_id: "disp", severity: "high", message: "Loss high", raised_by_rule: "loss-high", raised_by_rule_id: ruleMetric, raised_at: ago(40), cleared_at: ago(26), acknowledged: false, active: false, dedup_key: "k" }],
        });
      if (path === "/systems/sys/alarms")
        return json({
          alarms: [
            { id: "s1", owner_kind: "component", component: "rack-a.sw-01", component_id: uuidFor("lane-sw"), severity: "high", message: "Disk full", raised_by_rule: "storage-full", raised_at: ago(40), cleared_at: ago(26), acknowledged: false, active: false, dedup_key: "k1" },
            { id: "s2", owner_kind: "system", component: "", severity: "high", message: "Routing unsure", raised_by_rule: "routing-confidence-display", raised_at: ago(30), cleared_at: ago(20), acknowledged: false, active: false, dedup_key: "k2" },
          ],
        });
      if (path.endsWith("/alarms")) return json({ alarms: [] });
      if (path.endsWith("/commands")) return json({ commands: o.commands ?? [] });
      if (path === "/auth/me") return json({ user: { id: "u-dev", kind: "person" }, person: { username: "dev" }, grants: [], permissions: o.permissions ?? ["*:*"], fleet_permissions: o.fleet ?? o.permissions ?? ["*:*"] });
      if (path === "/event-rules") return json({ event_rules: [{ id: ruleMetric, name: "loss-high", sample_lane: "metric", sample_key: "packet-loss" }] });
      if (path === "/components/disp/properties")
        return json({ properties: [{ property_type_name: "signal-state", label: "Signal State", property_type_id: "p", data_type: "string", from_contract: true, is_set: false, required: false }] });
      if (path === "/components/disp/metrics")
        return json({ metrics: [{ metric_type_name: "packet-loss", label: "Packet Loss", unit: "ratio", from_contract: true, is_sampled: true }] });
      if (path.endsWith("/properties") || path.endsWith("/metrics")) return json({ properties: [], metrics: [] });
      if (path === "/systems/sys/members")
        return json({
          members: [
            { component: "rack-a.sw-01", component_id: uuidFor("lane-sw"), component_health: "healthy", primary: true, system: "sys", system_count: 1, system_id: "sys" },
            { component: "rack-a.sw-02", component_id: uuidFor("lane-sw2"), component_health: "outage", primary: true, system: "sys", system_count: 1, system_id: "sys" },
          ],
        });
      if (path === "/components") return json({ components: [{ id: uuidFor("lane-sw"), name: "rack-a.sw-01", label: "Core Switch" }, { id: uuidFor("lane-sw2"), name: "rack-a.sw-02" }] });
      if (path === "/endpoints") return json({ endpoints: [{ id: uuidFor("lane-e1"), name: "ctl", transport: "wss", component_id: "disp", driver: "kestrel" }] });
      if (path === "/drivers") return json({ drivers: [{ id: uuidFor("lane-d1"), name: "kestrel", label: "Kestrel", official: true, spec: { version: 1, transport: "wss", commands: [{ command_type: "power", request: {} }] } }] });
      if (path === "/severity-levels") return json({ severity_levels: [{ name: "high", label: "High", color: "red", rank: 4, outage: true }] });
      if (path === "/views:run") {
        const b = body!.bindings[0];
        const result = { covered_from: ago(10000), cursor: "b.1", entities: [], from: b.from, to: b.to } as Record<string, unknown>;
        if (b.primitive === "event") result.events = o.events ?? [];
        if (b.primitive === "log") result.logs = [];
        if (b.primitive === "property") result.property = [{ entity: "disp", key: "signal-state", instance: "", carried_in: "locked", points: [{ ts: ago(30), value: "lost" }] }];
        if (b.primitive === "metric")
          result.metric = [{ entity: "disp", key: "packet-loss", instance: "", buckets: [{ ts: ago(30), count: 3, min: 0.02, max: 0.06, avg: 0.04, last: 0.04 }] }];
        return json({ cursor: "b.1", now: new Date(now).toISOString(), results: [result] });
      }
      return json({});
    }),
  );
}

function mount(o: { kind?: "components" | "systems"; id?: string; open?: number; commands?: boolean } = {}) {
  const cursor = createCursor();
  render(() => (
    <CursorProvider cursor={cursor}>
      <TimelineOverlay starred={starredProp()}
        kind={o.kind ?? "components"}
        id={o.id ?? "disp"}
        range={hour}
        openCommand={o.open}
        commands={o.commands === false ? undefined : { component: "disp", name: "disp", componentId: "disp" }}
      />
    </CursorProvider>
  ));
  return cursor;
}

const issued = (over: Record<string, unknown> = {}) => ({
  id: 7, command_type: "power", component: "disp", component_id: "disp", status: "settled", phase: "settled", settle_mode: "reply", settle_window_seconds: 15,
  issued_at: ago(30), deadline: ago(29), delivery_count: 1, reason: "the reply carried on, the intended value", intended: "on", issuer: "dev", ...over,
});

describe("TimelineOverlay as the one home", () => {
  it("reads lane rows by the catalog's label, the raw key on the tooltip", async () => {
    stub();
    mount();
    const prop = await screen.findByTestId("timeline-property-row");
    expect(prop.textContent).toContain("Signal State");
    expect(prop.textContent).not.toContain("signal-state");
    const metric = await screen.findByTestId("timeline-metric-row");
    expect(metric.textContent).toContain("Packet Loss");
    expect(metric.textContent).toContain("%");
    expect(metric.textContent).not.toContain("ratio");
  });

  it("reads a metric's value at the cursor as a percent, not a raw ratio", async () => {
    stub();
    const cursor = mount();
    await screen.findByTestId("timeline-metric-row");
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    cursor.set(now - 30 * MIN);
    await waitFor(() => expect(screen.getByTestId("timeline-readout").textContent).toContain("Packet Loss 4%"));
    expect(screen.getByTestId("timeline-readout").textContent).not.toContain("0.04");
  });

  // A system's lanes hold the members and alarms the reader may read (#4100).
  it.each([
    ["a reader of everything", ["*:*"], true],
    ["a reader of one location", [], false],
  ])("counts a system's members and alarms only for who sees them all: %s", async (_who, fleet, counted) => {
    stub({ fleet, members: true });
    mount({ kind: "systems", id: "sys" });
    const members = await screen.findByTestId("timeline-lane-members");
    const alarms = screen.getByTestId("timeline-lane-alarms");
    await waitFor(() => expect(screen.getByTestId("timeline-overlay").textContent).toContain("Disk full"));
    expect(/\d/.test(members.textContent!)).toBe(counted);
    expect(/\d/.test(alarms.textContent!)).toBe(counted);
  });

  it("keeps the teaching line in an InfoTip, not on the page, and draws no second heading", async () => {
    stub();
    mount();
    await screen.findByTestId("timeline-property-row");
    expect(screen.queryByText(/Hover the lanes to read them at one instant/)).toBeNull();
    expect(screen.getByRole("button", { name: /About the timeline/ })).toBeTruthy();
    expect(screen.queryByText("Timeline", { selector: ".eyebrow, .eyebrow *" })).toBeNull();
  });

  it("folds a lane group with nothing in range to its header and count, and the chevron opens it", async () => {
    stub();
    mount();
    await screen.findByTestId("timeline-property-row");
    const events = screen.getByTestId("timeline-lane-events");
    expect(events.getAttribute("aria-expanded")).toBe("false");
    expect(events.textContent).toContain("0");
    expect(screen.queryByTestId("timeline-events-row")).toBeNull();
    // A group with something in range is open.
    expect(screen.getByTestId("timeline-lane-properties").getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(events);
    expect(screen.getByTestId("timeline-lane-events").getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("No event recorded in this range.")).toBeTruthy();
  });

  it("opens a command's mark onto its quiet row, which opens to the grouped detail", async () => {
    stub({ commands: [issued()] });
    mount();
    const row = await screen.findByTestId("timeline-commands-row");
    await waitFor(() => expect(row.querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(row.querySelector("[role=button]")!);
    const detail = screen.getByTestId("timeline-detail");
    const item = within(detail).getByTestId("command-7");
    expect(item.textContent).toContain("the reply carried on, the intended value");
    expect(within(item).queryByTestId("command-detail")).toBeNull();
    fireEvent.click(within(item).getByRole("button", { name: "Details of power command 7" }));
    expect(within(item).getByRole("group", { name: "Result" })).toBeTruthy();
    // Its permalink is the Timeline's, never the retired Activity tab.
    const link = within(item).getByRole("link", { name: "Link to this command" });
    expect(link.getAttribute("href")).toBe("/components/disp?tab=timeline&command=7");
  });

  it("lists a command sent after the minute turned, without a reload (#3762)", async () => {
    // Open the page 100 ms before a whole minute, then let the minute pass.
    const turn = FROZEN_NOW + 60_000;
    vi.setSystemTime(turn - 100);
    stub({ commands: [issued({ id: 9, issued_at: new Date(turn + 3_000).toISOString() })] });
    mount();
    await screen.findByTestId("timeline-lane-commands");
    expect(screen.queryByTestId("timeline-commands-row")?.querySelector("[role=button]") ?? null).toBeNull();
    vi.setSystemTime(turn + 5_000);
    // The clock's own timer fires when the minute turns, a moment later.
    await waitFor(() => expect(screen.getByTestId("timeline-commands-row").querySelector("[role=button]")).toBeTruthy());
  });

  it("says a command sent seconds ago was sent ago, not in the future (#3747)", async () => {
    // The page opens at :30 and its range clock stays there; 21 s later a command sent at :40 is opened.
    const open = FROZEN_NOW + 30_000;
    vi.setSystemTime(open);
    stub({ commands: [issued({ id: 10, issued_at: new Date(open + 10_000).toISOString() })] });
    mount();
    await screen.findByTestId("timeline-commands-row");
    vi.setSystemTime(open + 21_000);
    const row = screen.getByTestId("timeline-commands-row");
    await waitFor(() => expect(row.querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(row.querySelector("[role=button]")!);
    const item = within(screen.getByTestId("timeline-detail")).getByTestId("command-10");
    expect(item.textContent).not.toMatch(/\bin \d+s/);
    expect(item.textContent).toMatch(/11s ago/);
  });

  it("opens the command it is asked for", async () => {
    stub({ commands: [issued(), issued({ id: 8, issued_at: ago(10) })] });
    mount({ open: 7 });
    const item = await screen.findByTestId("command-7");
    expect(within(item).getByTestId("command-detail")).toBeTruthy();
    expect(screen.getByTestId("timeline-lane-commands").getAttribute("aria-expanded")).toBe("true");
  });

  it("does not reopen the asked-for command's detail once the operator closed it, whatever the next read brings", async () => {
    stub({ commands: [issued(), issued({ id: 8, issued_at: ago(10) })] });
    mount({ open: 7 });
    await screen.findByTestId("command-7");
    fireEvent.click(within(screen.getByTestId("timeline-detail")).getByRole("button", { name: "Close" }));
    expect(screen.queryByTestId("timeline-detail")).toBeNull();
    // The cluster memo recomputes when the range's window slides on a read.
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("timeline-detail")).toBeNull();
  });

  it("offers Issue a command in the commands lane to a caller who may issue, on a component a driver can reach", async () => {
    stub({ commands: [issued()] });
    mount();
    expect(await screen.findByRole("button", { name: "Issue a command" })).toBeTruthy();
    cleanup();
    stub({ commands: [issued()], permissions: ["*:read"] });
    mount();
    await screen.findByTestId("timeline-commands-row");
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
  });

  it("says, in an empty commands lane, why nothing can reach a component no driver binds a command for", async () => {
    stub();
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const req = input instanceof Request ? input : new Request(String(input));
      const path = new URL(req.url).pathname.replace(/^\/api\/v1/, "");
      const json = (b: unknown) => new Response(JSON.stringify(marked(b)), { status: 200, headers: { "content-type": "application/json" } });
      if (path === "/endpoints") return json({ endpoints: [] });
      if (path === "/drivers") return json({ drivers: [] });
      if (path === "/auth/me") return json({ user: { id: "u-dev", kind: "person" }, person: { username: "dev" }, grants: [], permissions: ["*:*"] });
      if (path.endsWith("/health")) return json({ health: "healthy", transitions: [] });
      if (path.endsWith("/commands")) return json({ commands: [] });
      if (path === "/views:run") return json({ cursor: "b", now: new Date(now).toISOString(), results: [{ events: [], logs: [], property: [], metric: [], entities: [] }] });
      return json({ alarms: [], properties: [], metrics: [], event_rules: [], severity_levels: [] });
    }));
    mount();
    fireEvent.click(await screen.findByTestId("timeline-lane-commands"));
    const none = await screen.findByTestId("commands-no-reach");
    expect(none.textContent).toMatch(/none can reach it: no driver is attached to its endpoints/);
  });

  it("folds a system's member health into a labelled group", async () => {
    stub();
    mount({ kind: "systems", id: "sys", commands: false });
    const group = await screen.findByTestId("timeline-lane-members");
    expect(group.getAttribute("aria-expanded")).toBe("false");
    await waitFor(() => expect(screen.getByTestId("timeline-lane-members").textContent).toContain("2"));
    expect(screen.queryAllByTestId("timeline-member-row")).toHaveLength(0);
    fireEvent.click(group);
    await waitFor(() => expect(screen.getAllByTestId("timeline-member-row")).toHaveLength(2));
    const rows = screen.getAllByTestId("timeline-member-row");
    // The label where there is one, the name where there is not.
    expect(rows[0].textContent).toContain("Core Switch");
    expect(rows[0].textContent).not.toContain("rack-a.sw-01");
    expect(rows[1].textContent).toContain("rack-a.sw-02");
  });

  // #3573: a member lane marks only its own first record. A member recorded
  // before the window draws no band, even inside a newer system, and one
  // recorded later draws its own, not the system's.
  it("draws each member's own history band and never the system's on a member lane", async () => {
    stub({ firstRecorded: { sys: ago(30), [uuidFor("lane-sw")]: ago(90), [uuidFor("lane-sw2")]: ago(15) } });
    mount({ kind: "systems", id: "sys", commands: false });
    fireEvent.click(await screen.findByTestId("timeline-lane-members"));
    await waitFor(() => expect(screen.getAllByTestId("timeline-member-row")).toHaveLength(2));
    await waitFor(() => expect(within(screen.getAllByTestId("timeline-member-row")[1]).queryByTestId("timeline-history-band")).not.toBeNull());
    const [older, newer] = screen.getAllByTestId("timeline-member-row");
    expect(within(older).queryByTestId("timeline-history-band")).toBeNull();
    const own = within(newer).getByTestId("timeline-history-band");
    const sysBand = screen.getAllByTestId("timeline-history-band").find((b) => !b.closest("[data-testid=timeline-member-row]"))!;
    expect(Number(own.getAttribute("width"))).toBeGreaterThan(Number(sysBand.getAttribute("width")));
  });

  it("labels a member's alarm by its label and a system's own alarm as this system", async () => {
    stub();
    mount({ kind: "systems", id: "sys", commands: false });
    await waitFor(() => expect(screen.getAllByTestId("timeline-alarm-row")).toHaveLength(2));
    await waitFor(() => expect(screen.getAllByTestId("timeline-alarm-row")[0].textContent).toContain("Core Switch"));
    const rows = screen.getAllByTestId("timeline-alarm-row");
    const text = rows.map((r) => r.textContent ?? "");
    expect(text.some((t) => t.includes("Core Switch · storage-full") && !t.includes("rack-a.sw-01"))).toBe(true);
    expect(text.some((t) => t.includes("This system · routing-confidence-display"))).toBe(true);
    expect(text.some((t) => t.trimStart().startsWith("·"))).toBe(false);
  });
});

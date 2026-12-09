import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import PlatformHealth from "./PlatformHealth";
import { PLATFORM_SIM_KEY, PLATFORM_VIEW_KEY, WARMING_UP, type PlatformServer, type PlatformSimOutpost, type PlatformSimulation, type PlatformView } from "../lib/platformhealth";
import { SIMULATION_KEY, type SimFleet } from "../lib/simulation";
import { OUTPOST_DOWN_AFTER_MS } from "../lib/outposts";
import { ME_KEY, type Me } from "../lib/auth";
import { AUTH_STATUS_KEY } from "../lib/authStatus";
import { uuidFor } from "../lib/testids";
import { tipOf } from "../test-tip";
import { axeViolations } from "../test-axe";

// The Platform health page (#1644): a header (the build running, its uptime,
// the platform health linking to its system, a lab badge) over an outpost table
// whose columns are the groups the view returns. The view is seeded into the
// query cache, so no server is needed; every clock is the body's read_at.
const readAt = "2026-11-09T12:00:00Z";
const readMs = Date.parse(readAt);
const ago = (ms: number) => new Date(readMs - ms).toISOString();
const viewer: Me = { user: { id: "v", kind: "person" }, permissions: ["*:read"], grants: [] };

const full: PlatformView = {
  read_at: readAt,
  lab: true,
  figures_read: true,
  system: { id: uuidFor("platform"), name: "omniglass-platform", health: "degraded" },
  servers: [{ component: uuidFor("server"), name: "lab-server", version: "v9.9.9", started_at: ago((2 * 3600 + 5 * 60) * 1000), health: "healthy", groups: [], alarms: [] }],
  groups: [
    { name: "checkin", label: "Checkin", keys: [{ name: "checkin-age", label: "Check-in Age", unit: "s", description: "Seconds since the outpost last checked in." }] },
    { name: "commands", label: "Commands", keys: [{ name: "command-pending-count", label: "Pending Commands", unit: "", description: "Commands waiting on the outpost." }] },
  ],
  outposts: [
    {
      name: "edge-alpha", label: "Edge Alpha", enrolled: true, last_heartbeat_at: ago(3000),
      component: uuidFor("alpha"), health: "healthy", loss: 0.03,
      figures: { "checkin-age": { value: 3, observed_at: ago(3000) } },
    },
    {
      name: "edge-bravo", label: "", enrolled: true, last_heartbeat_at: ago(OUTPOST_DOWN_AFTER_MS + 1),
      component: uuidFor("bravo"), health: "outage",
      figures: { "checkin-age": { value: 400, observed_at: ago(1000) }, "command-pending-count": { value: 0, observed_at: ago(1000) } },
    },
  ],
  loss_hops: ["outpost"],
  pipeline: {
    keys: [{ name: "delivery-loss-ratio", label: "Delivery Loss", unit: "", description: "The share of what went in that did not come out." }],
    hops: [
      {
        id: "outpost", label: "Outpost", description: "The outpost's spool.", component_class: "outpost",
        keys: ["delivery-in-count", "delivery-out-count", "delivery-loss-ratio"],
        kinds: [{ kind: "metric", newest: { in: 10, out: 10, loss: 0 }, last_hour: { in: 100, out: 97, loss: 0.03 } }],
        total: { newest: { in: 10, out: 10, loss: 0 }, last_hour: { in: 100, out: 97, loss: 0.03 } },
        by_component: [],
      },
    ],
    end_to_end: [{ kind: "metric", newest: 0, last_hour: 0.03 }],
    end_to_end_total: { newest: 0, last_hour: 0.03 },
  },
};

// A server's four panels (#1645), as the view returns them: the catalog facts
// per key and the latest figure per key and instance, a ranked key's already
// cut and ordered by the server.
const SLOW = "GET /api/v1/components/{name} 2xx";
const FAST = "GET /api/v1/fast 2xx";
function panels(figures: boolean): PlatformServer["groups"] {
  const f = (key: string, instance: string, value: number) => (figures ? [{ key, instance, value, observed_at: ago(1000) }] : []);
  return [
    {
      name: "requests", label: "Requests",
      keys: [
        { name: "http-request-duration-max", label: "Slowest Request", unit: "ms", description: "The slowest request in the window, per route.", rank: 10 },
        { name: "db-pool-acquired", label: "Pool In Use", description: "Connections in use.", of: "db-pool-max" },
        { name: "db-pool-max", label: "Pool Size", description: "The pool's size." },
      ],
      figures: [...f("http-request-duration-max", SLOW, 812), ...f("http-request-duration-max", FAST, 3), ...f("db-pool-acquired", "", 4), ...f("db-pool-max", "", 20)],
    },
    { name: "ingest", label: "Ingest", keys: [{ name: "ingest-lag", label: "Ingest Lag", unit: "s", description: "How far ingest runs behind." }], figures: f("ingest-lag", "", 2.5) },
    { name: "queues", label: "Queues", keys: [{ name: "outbox-queued-depth", label: "Outbox Queued", description: "Effects waiting." }], figures: f("outbox-queued-depth", "", 0) },
    { name: "retention", label: "Retention", keys: [{ name: "retention-behind", label: "Retention Behind", unit: "d", description: "Days past due." }], figures: [...f("retention-behind", "event", 0), ...f("retention-behind", "metric", 1)] },
  ];
}

const twoServers = (): PlatformView => ({
  ...full,
  servers: [
    { component: uuidFor("server"), name: "lab-server", version: "v9.9.9", started_at: ago(1000), health: "healthy", groups: panels(true), alarms: [] },
    { component: uuidFor("server-b"), name: "lab-server-b", version: "v9.9.9", started_at: ago(1000), health: "healthy", groups: panels(true), alarms: [] },
  ],
});

// emptySeries answers every panel's view binding with an empty history, and
// holds its watch open with nothing on it, so a mounted page's sparklines
// resolve without a server.
function emptySeries() {
  const fetchSpy = vi.fn((req: Request) => {
    if (new URL(req.url).pathname.endsWith("/views:watch")) {
      return Promise.resolve(new Response(new ReadableStream(), { status: 200, headers: { "content-type": "text/event-stream" } }));
    }
    const result = { cursor: "boot.1", covered_from: ago(3600_000), from: ago(3600_000), to: readAt, entities: [], metric: [] };
    return Promise.resolve(new Response(
      JSON.stringify({ cursor: "boot.1", now: readAt, results: [result] }),
      { status: 200, headers: { "content-type": "application/json" } },
    ));
  });
  vi.stubGlobal("fetch", fetchSpy);
  return fetchSpy;
}

// A seeded view mounts on a client that never retries; a refused one (null)
// mounts on the production default, three retries with backoff, so only the
// page's own retry policy can surface the refusal promptly.
// The simulator fleet is seeded disconnected unless a test connects one, so
// the simulation section's condition is the test's to set.
const disconnected: SimFleet = { connected: false, outposts: [] };
// Every section is open unless a test says which are: the sections fold to a
// summary line by default (#2446) and the page holds what is open in ?open=.
function openAll(view: PlatformView | null): string {
  return ["pipeline", "outposts", "simulation", ...(view?.servers ?? []).map((s) => `server-${s.name}`)].join(",");
}
// A reported row's chart toggle: the button in its first cell, which carries the
// disclosure state a row cannot.
const disclosure = (row: HTMLElement) => within(row).getByRole("button", { name: /^Chart for / });
function mount(view: PlatformView | null, sim: { me?: Me; fleet?: SimFleet; body?: PlatformSimulation; open?: string; presentation?: string } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: view ? { staleTime: Infinity, retry: false } : { staleTime: Infinity } } });
  if (view) qc.setQueryData([...PLATFORM_VIEW_KEY], view);
  qc.setQueryData([...ME_KEY], sim.me ?? viewer);
  qc.setQueryData([...SIMULATION_KEY], sim.fleet ?? disconnected);
  qc.setQueryData([...AUTH_STATUS_KEY], { bootstrapped: true, lab: true, presentation: sim.presentation ?? "lab", sso_providers: [] });
  if (sim.body) qc.setQueryData([...PLATFORM_SIM_KEY], sim.body);
  // Under the console's own base, so an in-app link proves it routes there.
  const open = sim.open ?? openAll(view);
  window.history.pushState({}, "", open ? `/web/platform?open=${open}` : "/web/platform");
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route path="*" component={PlatformHealth} />
      </Router>
    </QueryClientProvider>
  ));
  return Object.assign(r, { qc });
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// refuse answers /views/platform with the server's own 403 body, so the page's
// query runs for real through its retry policy.
function refuse() {
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(
    JSON.stringify({ title: "Forbidden", status: 403, detail: "forbidden" }),
    { status: 403, headers: { "content-type": "application/problem+json" } },
  ))));
}


describe("PlatformHealth page", () => {
  it("keeps a long version on one line inside its tile and carries the full text as a tooltip", async () => {
    const long = "fbb3d54eb-dirty-20261117T233000Z";
    mount({ ...full, servers: [{ ...full.servers![0], version: long }] });
    const tile = screen.getByTestId("platform-version");
    expect(await tipOf(tile)).toBe(long);
    for (const c of ["min-w-0", "overflow-hidden", "whitespace-nowrap", "text-ellipsis"]) expect(tile).toHaveClass(c);
  });

  it("heads the page with the build, its uptime at read_at, the health linking to its system, and the lab badge", () => {
    mount(full);
    const header = screen.getByTestId("platform-header");
    expect(within(header).getByText("v9.9.9")).toBeInTheDocument();
    expect(within(header).getByText("2h 5m")).toBeInTheDocument();
    const health = within(header).getByTestId("platform-health");
    expect(health.closest("a")).toHaveAttribute("href", `/web/systems/${uuidFor("platform")}`);
    expect(health).toHaveTextContent("degraded");
    // The banner says "Lab instance"; the page does not say it a second time.
    expect(screen.queryByTestId("platform-lab")).toBeNull();
    expect(screen.queryByText("Lab instance")).toBeNull();
  });

  // The header teaches through a keyboard-reachable tooltip, not a title
  // attribute a tab walk never reaches: focusing the column's trigger reveals
  // its catalog description.
  it("renders one column per key, by group, each headed with its catalog description", async () => {
    mount(full);
    const table = screen.getByTestId("platform-outposts");
    expect(within(table).getByText("Checkin")).toBeInTheDocument();
    expect(within(table).getByText("Commands")).toBeInTheDocument();
    const trigger = within(table).getByRole("button", { name: "Check-in Age" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    trigger.focus();
    expect(await screen.findByText("Seconds since the outpost last checked in.")).toBeInTheDocument();
  });

  it("gives each outpost a row: the pill at read_at, its figures, not reported for a missing one, and its health as the row's tone", () => {
    mount(full);
    const alpha = screen.getByTestId("platform-outpost-edge-alpha");
    expect(within(alpha).getByText("up")).toBeInTheDocument();
    expect(within(alpha).getByText("3 s")).toBeInTheDocument();
    expect(within(alpha).getByText("not reported")).toBeInTheDocument();
    const bravo = screen.getByTestId("platform-outpost-edge-bravo");
    expect(within(bravo).getByText("down")).toBeInTheDocument();
    expect(within(bravo).getByText("0")).toBeInTheDocument();
    expect(bravo).toHaveAttribute("data-health", "outage");
    expect(bravo.className).toContain("bg-error/5");
  });

  // Where work is lost (#1646): the pipeline sits above the outpost table, and
  // each outpost's Loss group is its own hops' composed ratio, headed with a
  // tooltip that names those hops.
  it("draws the pipeline above the outpost table", () => {
    mount(full);
    const pipeline = screen.getByTestId("pipeline");
    expect(within(pipeline).getByTestId("pipeline-hop-outpost")).toBeInTheDocument();
    expect(within(pipeline).getByTestId("pipeline-end-to-end")).toHaveTextContent("3%");
  });

  it("shows each outpost's composed loss under a Loss group, not reported for an outpost with none", async () => {
    mount(full);
    const table = screen.getByTestId("platform-outposts");
    expect(within(table).getByText("Loss")).toBeInTheDocument();
    const alpha = screen.getByTestId("platform-outpost-edge-alpha");
    const alphaLoss = alpha.querySelector('[data-figure="loss"]')!;
    expect(alphaLoss).toHaveTextContent("3%");
    expect(alphaLoss.className).toContain("text-error");
    const bravoLoss = screen.getByTestId("platform-outpost-edge-bravo").querySelector('[data-figure="loss"]')!;
    expect(bravoLoss).toHaveTextContent("not reported");
    const trigger = within(table).getByRole("button", { name: "Outpost Loss" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    trigger.focus();
    expect(await screen.findByText(/own outpost hop took in over the last hour/)).toBeInTheDocument();
  });

  it("opens a row onto its platform component, with a secondary link to the outpost's blade", () => {
    mount(full);
    const alpha = screen.getByTestId("platform-outpost-edge-alpha");
    expect(within(alpha).getByRole("link", { name: "Edge Alpha" })).toHaveAttribute("href", `/web/components/${uuidFor("alpha")}`);
    expect(within(alpha).getByRole("link", { name: "Open edge-alpha in Outposts" })).toHaveAttribute("href", "/web/outposts?open=edge-alpha");
  });

  it("without platform reach renders the outpost rows and the fleet-wide-read line, with no console error", () => {
    const errors = vi.spyOn(console, "error");
    const bare: PlatformView = {
      read_at: readAt, lab: false, figures_read: false, servers: [], groups: full.groups,
      system: null as unknown as undefined,
      outposts: [{ name: "edge-alpha", label: "", enrolled: true, last_heartbeat_at: ago(1000) }, { name: "edge-new", label: "", enrolled: false }],
      loss_hops: ["outpost"],
    };
    mount(bare);
    expect(screen.getByTestId("platform-outpost-edge-alpha")).toBeInTheDocument();
    expect(screen.getByTestId("platform-outpost-edge-new")).toBeInTheDocument();
    expect(screen.getByTestId("platform-reach")).toHaveTextContent(/fleet-wide read/);
    expect(screen.queryByTestId("platform-lab")).toBeNull();
    expect(screen.queryByTestId("platform-health")).toBeNull();
    // No pipeline without platform reach, and the reach line is said once.
    expect(screen.queryByTestId("pipeline")).toBeNull();
    expect(screen.getAllByRole("note")).toHaveLength(1);
    expect(errors).not.toHaveBeenCalled();
  });

  // A scoped outpost read is refused (403): the page says which read it needs at
  // once, instead of a loading line that never resolves.
  it("on a refusal says the page needs a fleet-wide platform read, with no loading line", async () => {
    refuse();
    mount(null);
    const refusal = await screen.findByRole("alert");
    expect(refusal).toHaveTextContent(/fleet-wide platform read/);
    // A refusal is an answer about the caller's read, not a fault: warning, not error.
    expect(refusal.className).toContain("alert-warning");
    expect(refusal.className).not.toContain("alert-error");
    expect(screen.queryByText(/Loading the platform/)).toBeNull();
    expect(screen.queryByTestId("platform-outposts")).toBeNull();
  });

  it("gives each server its own panel set, closed until opened, each panel the groups and ranked routes the view returns, in order", () => {
    emptySeries();
    mount(twoServers(), { open: "server-lab-server,server-lab-server-b" });
    const first = screen.getByTestId("server-panels-lab-server");
    const second = screen.getByTestId("server-panels-lab-server-b");
    for (const set of [first, second]) {
      const names = Array.from(set.querySelectorAll("[data-panel]")).map((el) => el.getAttribute("data-panel"));
      expect(names).toEqual(["requests", "ingest", "queues", "retention"]);
    }
    const requests = within(first).getByTestId("server-panel-requests");
    const routes = within(requests).getAllByTestId("panel-row-http-request-duration-max");
    expect(routes.map((r) => r.getAttribute("data-instance"))).toEqual([SLOW, FAST]);
    expect(routes[0]).toHaveTextContent("812 ms");
    expect(within(requests).getByTestId("panel-row-db-pool-acquired")).toHaveTextContent("4 / 20");
    expect(within(first).getByTestId("server-panel-ingest")).toHaveTextContent("2.5 s");
    const lanes = within(within(first).getByTestId("server-panel-retention")).getAllByTestId("panel-row-retention-behind");
    expect(lanes.map((r) => r.getAttribute("data-instance"))).toEqual(["event", "metric"]);
  });

  // A failure count reads against its attempts (#1769), path by path: a
  // healthy path's 0 landed beside its requests reads "0 / n", not "not
  // reported", and the attempts key is the pair's second figure, not a row
  // of its own.
  it("reads each path's failures against its own requests, a healthy path as 0 of n", () => {
    emptySeries();
    const at = ago(1000);
    const groups: PlatformServer["groups"] = [
      {
        name: "requests", label: "Requests",
        keys: [
          { name: "bus-request-failure-count", label: "Bus Request Failures", description: "Requests the server failed.", of: "bus-request-count" },
          { name: "bus-request-count", label: "Bus Requests", description: "Requests the server handled." },
        ],
        figures: [
          { key: "bus-request-count", instance: "heartbeat", value: 240, observed_at: at },
          { key: "bus-request-count", instance: "command-pull", value: 120, observed_at: at },
          { key: "bus-request-failure-count", instance: "heartbeat", value: 0, observed_at: at },
          { key: "bus-request-failure-count", instance: "command-pull", value: 2, observed_at: at },
        ],
      },
    ];
    mount({ ...full, servers: [{ component: uuidFor("server"), name: "lab-server", started_at: at, health: "healthy", groups, alarms: [] }] });
    const requests = screen.getByTestId("server-panel-requests");
    const rows = within(requests).getAllByTestId("panel-row-bus-request-failure-count");
    const byPath = Object.fromEntries(rows.map((r) => [r.getAttribute("data-instance"), r.textContent ?? ""]));
    expect(byPath.heartbeat).toContain("0 / 240");
    expect(byPath["command-pull"]).toContain("2 / 120");
    expect(within(requests).queryByTestId("panel-row-bus-request-count")).toBeNull();
  });

  it("marks each panel set's heading as a disclosure button, expanded only while the set is open", async () => {
    emptySeries();
    mount(twoServers(), { open: "server-lab-server" });
    const trigger = (name: string) => within(screen.getByTestId(`server-panels-${name}`)).getByRole("button", { name: new RegExp(`^Server ${name}`) });
    expect(trigger("lab-server")).toHaveAttribute("aria-expanded", "true");
    expect(trigger("lab-server-b")).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(trigger("lab-server-b"));
    await waitFor(() => expect(trigger("lab-server-b")).toHaveAttribute("aria-expanded", "true"));
    expect(decodeURIComponent(window.location.search)).toBe("?open=server-lab-server,server-lab-server-b");
  });

  it("renders a server with no samples yet as not reported on every panel, with no series read and no console error", () => {
    const errors = vi.spyOn(console, "error");
    const fetchSpy = emptySeries();
    mount({ ...full, servers: [{ component: uuidFor("server"), name: "lab-server", started_at: ago(1000), health: "unknown", groups: panels(false), alarms: [] }] });
    const set = screen.getByTestId("server-panels-lab-server");
    for (const name of ["requests", "ingest", "queues", "retention"]) {
      const panel = within(set).getByTestId(`server-panel-${name}`);
      const rows = panel.querySelectorAll("[data-testid^=panel-row-]");
      expect(rows.length).toBeGreaterThan(0);
      for (const r of Array.from(rows)) expect(r).toHaveTextContent("not reported");
    }
    // A ranked key with no window yet is one not-reported row under its own
    // name: there is no route to rank, so no instance (and no owner-level series).
    const requests = within(set).getByTestId("server-panel-requests");
    expect(requests).not.toHaveTextContent("owner-level");
    expect(requests).not.toHaveTextContent("newest window");
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(errors).not.toHaveBeenCalled();
  });

  it("flags only the panel an open alarm names a key of, with the alarm's message", () => {
    emptySeries();
    const v = twoServers();
    v.servers![0].alarms = [{ rule: "retention-behind", key: "retention-behind", severity: "warning", message: "metric retention is 1 day behind", raised_at: ago(60_000) }];
    mount(v);
    const set = screen.getByTestId("server-panels-lab-server");
    expect(within(set).getByTestId("server-panel-retention")).toHaveAttribute("data-flagged", "true");
    expect(within(set).getByTestId("server-panel-retention")).toHaveTextContent("metric retention is 1 day behind");
    expect(within(set).getByTestId("server-panel-requests")).toHaveAttribute("data-flagged", "false");
  });

  it("binds each open panel's sampled keys once, over the last hour, and streams every binding on one connection", async () => {
    const fetchSpy = emptySeries();
    mount(twoServers(), { open: "server-lab-server" });
    const requests = () => fetchSpy.mock.calls.map(([req]) => req);
    await vi.waitFor(() => expect(requests().some((r) => new URL(r.url).pathname.endsWith("/views:watch"))).toBe(true));
    const runs = await Promise.all(
      requests()
        .filter((r) => new URL(r.url).pathname.endsWith("/views:run"))
        .map(async (r) => ((await r.clone().json()) as { bindings: { refs: string[]; keys: string[]; window_seconds: number; step_seconds: number }[] }).bindings),
    );
    // One read per panel of the open set, each a single binding.
    expect(runs).toHaveLength(4);
    const requestsPanel = runs.find((b) => b[0].keys.includes("http-request-duration-max"))![0];
    expect(requestsPanel).toMatchObject({ refs: [uuidFor("server")], keys: ["http-request-duration-max", "db-pool-acquired"], window_seconds: 3600, step_seconds: 60 });
    // Only the open set binds: the second server's is closed.
    expect(runs.flat().some((b) => b.refs.includes(uuidFor("server-b")))).toBe(false);
    // Every panel rides one stream.
    const watches = requests().filter((r) => new URL(r.url).pathname.endsWith("/views:watch"));
    expect(watches).toHaveLength(1);
    expect(JSON.parse(new URL(watches[0].url).searchParams.get("bindings")!)).toHaveLength(4);
  });

  // The view polls, and every poll is a new body: an operator's location on the
  // page (a set they opened or closed, a row's chart, a key's tooltip) is the
  // same server, key and route in the next body, so it survives the poll.
  it("keeps an opened set, an expanded row and an open tooltip across a poll, with the poll's figures", async () => {
    emptySeries();
    const { qc } = mount(twoServers(), { open: "server-lab-server" });
    const first = screen.getByTestId("server-panels-lab-server");
    const second = screen.getByTestId("server-panels-lab-server-b");
    fireEvent.click(within(second).getByRole("button", { name: /^Server lab-server-b/ }));
    const slow = () => within(within(screen.getByTestId("server-panels-lab-server")).getByTestId("server-panel-requests")).getAllByTestId("panel-row-http-request-duration-max").find((r) => r.getAttribute("data-instance") === SLOW)!;
    const row = slow();
    fireEvent.click(row);
    expect(disclosure(row)).toHaveAttribute("aria-expanded", "true");
    const trigger = within(within(first).getByTestId("server-panel-ingest")).getByRole("button", { name: "Ingest Lag" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    trigger.focus();
    expect(await screen.findByText("How far ingest runs behind.")).toBeInTheDocument();

    const next = twoServers();
    next.servers![0].groups![0].figures![0].value = 900;
    qc.setQueryData([...PLATFORM_VIEW_KEY], next);
    await waitFor(() => expect(slow()).toHaveTextContent("900 ms"));

    expect(slow()).toBe(row);
    expect(disclosure(row)).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("server-panels-lab-server-b")).toBe(second);
    expect(within(second).getByRole("button", { name: /^Server lab-server-b/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("server-panels-lab-server")).toBe(first);
    expect(screen.getByText("How far ingest runs behind.")).toBeInTheDocument();
  });

  // What is open is held by the server's name in the URL, so a server that later
  // sorts ahead of it moves the index, not the set the operator is reading.
  it("keeps the set the operator is reading open when a new server sorts ahead of it", async () => {
    emptySeries();
    const { qc } = mount(twoServers(), { open: "server-lab-server" });
    const first = screen.getByTestId("server-panels-lab-server");
    expect(within(first).getByRole("button", { name: /^Server lab-server/ })).toHaveAttribute("aria-expanded", "true");
    const next = twoServers();
    next.servers = [
      { component: uuidFor("server-a"), name: "aa-server", version: "v9.9.9", started_at: ago(1000), health: "healthy", groups: panels(true), alarms: [] },
      ...next.servers!,
    ];
    qc.setQueryData([...PLATFORM_VIEW_KEY], next);
    await waitFor(() => expect(screen.getByTestId("server-panels-aa-server")).toBeInTheDocument());
    expect(screen.getByTestId("server-panels-lab-server")).toBe(first);
    expect(within(first).getByRole("button", { name: /^Server lab-server/ })).toHaveAttribute("aria-expanded", "true");
    expect(within(screen.getByTestId("server-panels-aa-server")).getByRole("button", { name: /^Server aa-server/ })).toHaveAttribute("aria-expanded", "false");
  });

  // A row's chart is a disclosure, so the keyboard reaches it as the pointer
  // does: a reported row takes focus and Enter or Space opens and closes it;
  // a not-reported row has no chart to open and is not a stop.
  it("opens a reported row's chart from the keyboard, and skips a row with nothing reported", () => {
    emptySeries();
    const v = twoServers();
    v.servers![0].groups![1].figures = [];
    mount(v);
    const set = screen.getByTestId("server-panels-lab-server");
    const row = within(within(set).getByTestId("server-panel-requests")).getAllByTestId("panel-row-http-request-duration-max")[0];
    const toggle = disclosure(row);
    expect(row).not.toHaveAttribute("aria-expanded");
    // A native button: Enter and Space reach the row as the click a button fires.
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    const lag = within(within(set).getByTestId("server-panel-ingest")).getByTestId("panel-row-ingest-lag");
    expect(lag).toHaveTextContent("not reported");
    expect(within(lag).queryByRole("button", { name: /^Chart for / })).toBeNull();
  });

  it("teaches each key through its catalog description, with a way onto its series on the server's platform component", async () => {
    emptySeries();
    mount(twoServers());
    const requests = within(screen.getByTestId("server-panels-lab-server")).getByTestId("server-panel-requests");
    const trigger = within(requests).getByRole("button", { name: "Slowest Request" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    trigger.focus();
    expect(await screen.findByText("The slowest request in the window, per route.")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: /series on lab-server/ });
    expect(link).toHaveAttribute("href", `/web/components/${uuidFor("server")}?tab=telemetry`);
    fireEvent.click(link);
    await waitFor(() => expect(window.location.pathname).toBe(`/web/components/${uuidFor("server")}`));
  });
});

// With a simulator (#1647): the section keys on the nav's "simulator"
// condition, a simulation reader with a simulator connected, never on lab.
const connected: SimFleet = { connected: true, outposts: [] };
const measured: PlatformSimOutpost = {
  outpost: "edge-alpha", state: "measured", start: ago(600_000), end: ago(60_000), brackets: 11, error: "",
  gaps: [
    { gap: "connect-not-accepted", protocol: "", count: 0, in: 40, ratio: 0, masked: 0, masked_by: "connections still in the kernel backlog at the end read", answered_late: 0, reading: "loss" },
    { gap: "sent-not-received", protocol: "http", count: 30, in: 120, ratio: 0.25, masked: 0, masked_by: "requests in flight at the outpost's end read", answered_late: 0, reading: "impaired" },
    { gap: "published-not-landed", protocol: "", count: 2, in: 40, ratio: 0.05, masked: 1, masked_by: "receipts landed in the margin before the window", answered_late: 0, reading: "loss" },
    { gap: "sent-not-received", protocol: "icmp", count: 0, in: 0, ratio: null, masked: 0, masked_by: "", answered_late: 0, reading: "not observed by the sim" },
  ],
  receipts: { landed: 42, margin: 1, backlog: 0, after_end: 0 },
  protocols: [{ protocol: "http", accepted: 9, received: 90, answered: 90, latency_ms: { p50: 1, p95: 2.5, p99: 4, n: 90 }, poll_targets: 1, in_flight_high: 2 }],
  in_flight_high: 2, queue_depth: null, busy_workers: null,
  devices: [{ component_id: uuidFor("display"), component: "lobby-display", received: { http: 90 }, impaired: true, unhit: false, system: "lobby", location_path: ["hq", "level-1"] }],
};
const simBody = (outposts: PlatformSimOutpost[]): PlatformSimulation => ({ read_at: readAt, window_seconds: 600, bracket_seconds: 60, outposts });

describe("PlatformHealth with a simulator", () => {
  it("is absent with no simulator connected, even on a lab instance", () => {
    mount(full, { body: simBody([measured]) });
    expect(screen.queryByTestId("platform-simulation")).toBeNull();
  });

  it("is absent in a showcase, simulator connected (#3225), and present in a lab", () => {
    mount(full, { fleet: connected, body: simBody([measured]), presentation: "showcase" });
    expect(screen.queryByTestId("platform-simulation")).toBeNull();
    cleanup();
    mount(full, { fleet: connected, body: simBody([measured]), presentation: "lab" });
    expect(screen.getByTestId("platform-simulation")).toBeInTheDocument();
  });

  it("is absent for a user who cannot read simulation", () => {
    const outpostReader: Me = { user: { id: "n", kind: "person" }, permissions: ["outpost:read", "component:read"], grants: [] };
    mount(full, { me: outpostReader, fleet: connected, body: simBody([measured]) });
    expect(screen.queryByTestId("platform-simulation")).toBeNull();
  });

  it("is present with a simulator connected: gaps worst first, each read by tone and naming its masking term", () => {
    mount({ ...full, lab: false }, { fleet: connected, body: simBody([measured]) });
    const section = screen.getByTestId("platform-simulation");
    expect(within(section).getByText(/last 10 minutes/)).toBeInTheDocument();
    const rows = within(section).getAllByTestId("platform-sim-gap");
    expect(rows.map((r) => r.getAttribute("data-ratio"))).toEqual(["0.25", "0.05", "0", ""]);
    expect(rows.map((r) => r.getAttribute("data-tone"))).toEqual(["expected", "fault", "calm", "calm"]);
    expect(rows[0]).toHaveTextContent("25.0%");
    expect(rows[1]).toHaveTextContent("1 in receipts landed in the margin before the window");
    expect(rows[2]).toHaveTextContent("connections still in the kernel backlog at the end read");
    expect(rows[2]).toHaveTextContent("any listener");
    expect(rows[2].className).toBe("");
  });

  it("links each device to its drawer on the Simulation page and and carries no unfinished marker", () => {
    mount(full, { fleet: connected, body: simBody([measured]) });
    const device = screen.getByTestId("platform-sim-device");
    expect(within(device).getByRole("link", { name: "lobby-display" })).toHaveAttribute("href", `/web/simulation?c=${uuidFor("display")}&tab=impairments`);
    expect(within(device).getByText("impaired")).toBeInTheDocument();
    expect(screen.getByTestId("platform-sim-protocol")).toHaveAttribute("data-accepted", "9");
    expect(screen.getByTestId("platform-sim-protocol")).toHaveAttribute("data-received", "90");
    expect(screen.getByTestId("platform-sim-protocol")).toHaveAttribute("data-poll-targets", "1");
    expect(screen.queryByText(/not wired yet/i)).toBeNull();
    expect(screen.queryByText("Queue depth")).toBeNull();
    expect(screen.queryByText("Busy workers")).toBeNull();
  });

  it("while warming up says why and shows no gap and no number", () => {
    const warming: PlatformSimOutpost = { ...measured, state: "warming up", start: null, end: null, brackets: 1, gaps: null, protocols: [], devices: [] };
    mount(full, { fleet: connected, body: simBody([warming]) });
    const card = screen.getByTestId("platform-sim-edge-alpha");
    expect(within(card).getByTestId("platform-sim-note")).toHaveTextContent(WARMING_UP);
    expect(within(card).queryByTestId("platform-sim-gaps")).toBeNull();
    expect(within(card).getByText("Batches landed").closest("div")!.parentElement).toHaveTextContent("-");
    expect(within(card).queryByText("42")).toBeNull();
  });
});


// The page fits a screen (#2446): every section folds to one line, a verdict and
// the one number that matters, and the open ones are held in the URL.
describe("PlatformHealth folded sections", () => {
  const summaries = () => screen.getAllByTestId("section-summary").map((el) => el.textContent);

  it("opens with every section folded to its summary line and nothing below it mounted", () => {
    mount({ ...twoServers(), servers: [{ ...twoServers().servers![0], alarms: [{ rule: "r", key: "ingest-lag", severity: "warning", message: "lag", raised_at: ago(1000) }] }] }, { open: "" });
    expect(summaries()).toEqual(["3% lost end to end, worst at Outpost (3%)", "1 open alarm, Ingest flagged", "1 of 2 up, 1 not up"]);
    expect(screen.queryByTestId("platform-outposts")).toBeNull();
    expect(screen.queryByTestId("pipeline")).toBeNull();
    expect(document.querySelector("[data-panel]")).toBeNull();
    for (const b of screen.getAllByRole("button", { expanded: false })) expect(b).toBeInTheDocument();
    expect(screen.getByTestId("platform-header")).toBeInTheDocument();
  });

  it("opens one section on demand and holds it in the URL, closing it drops the parameter", async () => {
    mount(full, { open: "" });
    fireEvent.click(screen.getByRole("button", { name: /^Outposts/ }));
    await waitFor(() => expect(screen.getByTestId("platform-outposts")).toBeInTheDocument());
    expect(window.location.search).toBe("?open=outposts");
    fireEvent.click(screen.getByRole("button", { name: /^Where work is lost/ }));
    await waitFor(() => expect(screen.getByTestId("pipeline")).toBeInTheDocument());
    expect(decodeURIComponent(window.location.search)).toBe("?open=outposts,pipeline");
    fireEvent.click(screen.getByRole("button", { name: /^Outposts/ }));
    await waitFor(() => expect(screen.queryByTestId("platform-outposts")).toBeNull());
    expect(window.location.search).toBe("?open=pipeline");
    fireEvent.click(screen.getByRole("button", { name: /^Where work is lost/ }));
    await waitFor(() => expect(screen.queryByTestId("pipeline")).toBeNull());
    expect(window.location.search).toBe("");
  });

  it("restores the open sections from the URL on a reload", () => {
    mount(full, { open: "outposts" });
    expect(screen.getByTestId("platform-outposts")).toBeInTheDocument();
    expect(screen.queryByTestId("pipeline")).toBeNull();
    expect(screen.getByRole("button", { name: /^Outposts/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: /^Where work is lost/ })).toHaveAttribute("aria-expanded", "false");
  });

  it("folds the simulator section too, with its own summary", () => {
    mount(full, { open: "", fleet: connected, body: simBody([{ ...measured, gaps: [{ ...measured.gaps![0] }] }]) });
    expect(summaries()).toContain("no loss, 1 device");
    expect(screen.queryByTestId("platform-sim-devices")).toBeNull();
  });
});

describe("PlatformHealth simulator device table", () => {
  const many = (n: number): PlatformSimOutpost => ({
    ...measured,
    devices: Array.from({ length: n }, (_, i) => ({
      component_id: uuidFor(`dev-${i}`), component: i % 2 === 0 ? "amp-1" : "camera-1", received: { http: i }, impaired: i === 3, unhit: i === 4,
      system: `system-${i}`, location_path: ["hq", `room-${i}`],
    })),
  });

  it("renders at most a page of rows and pages through the rest", async () => {
    mount(full, { fleet: connected, body: simBody([many(60)]) });
    const rows = () => screen.getAllByTestId("platform-sim-device");
    expect(rows()).toHaveLength(25);
    expect(screen.getByTestId("pager-range")).toHaveTextContent("1-25 of 60");
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(screen.getByTestId("pager-range")).toHaveTextContent("26-50 of 60"));
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(rows()).toHaveLength(10));
  });

  it("filters by name, system or place, back to the first page, and says when nothing matches", async () => {
    mount(full, { fleet: connected, body: simBody([many(60)]) });
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    const filter = screen.getByRole("searchbox", { name: /Filter edge-alpha's devices/ });
    fireEvent.input(filter, { target: { value: "room-17" } });
    await waitFor(() => expect(screen.getAllByTestId("platform-sim-device")).toHaveLength(1));
    expect(screen.getByTestId("pager-range")).toHaveTextContent("1-1 of 1");
    expect(screen.getByTestId("platform-sim-device-place")).toHaveTextContent("system-17 · hq / room-17");
    fireEvent.input(filter, { target: { value: "camera system-1" } });
    await waitFor(() => expect(screen.getAllByTestId("platform-sim-device").length).toBeGreaterThan(1));
    fireEvent.input(filter, { target: { value: "zzz" } });
    await waitFor(() => expect(screen.getByText("No device matches the filter.")).toBeInTheDocument());
  });

  it("tells repeated names apart by place and fills every State cell, aligned in the row's own cells", () => {
    mount(full, { fleet: connected, body: simBody([many(6)]) });
    const rows = screen.getAllByTestId("platform-sim-device");
    // Two amp-1 devices read apart by their system and place.
    const amps = rows.filter((r) => r.querySelector("a")!.textContent === "amp-1").map((r) => r.querySelector("[data-testid=platform-sim-device-place]")!.textContent);
    expect(new Set(amps).size).toBe(amps.length);
    for (const r of rows) {
      expect(r.querySelectorAll(":scope > td")).toHaveLength(4);
      expect(r.querySelector("[data-testid=platform-sim-device-state]")!.textContent).not.toBe("");
      expect(r.querySelector(":scope > td.flex")).toBeNull();
    }
    const states = rows.map((r) => r.querySelector("[data-testid=platform-sim-device-state]")!.textContent);
    expect(states).toEqual(expect.arrayContaining(["answering", "impaired", "due, never seen"]));
  });

  it("keeps the filter when the window flaps to restarted and back, which unmounts the table", async () => {
    const { qc } = mount(full, { fleet: connected, body: simBody([many(60)]) });
    fireEvent.input(screen.getByRole("searchbox", { name: /Filter edge-alpha's devices/ }), { target: { value: "room-1" } });
    await waitFor(() => expect(screen.getByTestId("pager-range")).toHaveTextContent("of 11"));
    qc.setQueryData([...PLATFORM_SIM_KEY], simBody([{ ...many(60), state: "restarted" }]));
    await waitFor(() => expect(screen.queryByTestId("platform-sim-devices")).toBeNull());
    qc.setQueryData([...PLATFORM_SIM_KEY], simBody([many(60)]));
    await waitFor(() => expect(screen.getByTestId("pager-range")).toHaveTextContent("1-11 of 11"));
    expect((screen.getByRole("searchbox", { name: /Filter edge-alpha's devices/ }) as HTMLInputElement).value).toBe("room-1");
  });
});

describe("PlatformHealth accessibility (#1970)", () => {
  // A server panel row opens its chart on Enter or click, so it is a focusable
  // row: aria-expanded is not allowed on a row outside a treegrid, and the
  // toggle's state belongs to a button.
  it("names each row's chart toggle by the row, so no two toggles read alike", () => {
    emptySeries();
    const { container } = mount(twoServers(), { open: "server-lab-server" });
    const names = Array.from(container.querySelectorAll("[data-testid^=panel-row-] button[aria-expanded]")).map((b) => b.getAttribute("aria-label"));
    expect(names.length).toBeGreaterThan(1);
    expect(new Set(names).size).toBe(names.length);
  });

  it("uses no ARIA attribute its element's role disallows", async () => {
    emptySeries();
    const { container } = mount(twoServers(), { open: "server-lab-server" });
    expect(container.querySelectorAll("[data-testid^=panel-row-]").length).toBeGreaterThan(0);
    expect(await axeViolations(container, ["aria-conditional-attr", "aria-prohibited-attr", "aria-allowed-attr"])).toEqual([]);
  });
});

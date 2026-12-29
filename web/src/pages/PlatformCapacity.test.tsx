import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "../testing/render";
import PlatformCapacity from "./PlatformCapacity";
import { kindLabel, queueName, type Capacity } from "../lib/capacity";
import { type SystemType } from "../lib/system_types";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { tipOf } from "../test-tip";
import { reply, serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// The Capacity page (#3281): each measured queue as actual beside forecast
// utilization, the bottleneck, the ceiling or its floor, the lists that are
// only there when something is on them, and the sizing. The fake server answers the
// read, the sizing and the refusal.
const viewer: Me = { user: { id: "v", kind: "person" }, permissions: ["*:read"], grants: [] };

const live: Capacity = {
  read_at: "2026-12-07T12:00:00Z",
  cost_hosts: null,
  bottleneck: "ingest",
  ceiling: { bottleneck: "ingest", withheld: false, rate_per_second: 1234 },
  evaluations_per_second: 5600,
  evaluations_per_second_label: "measured on this install",
  not_forecast_yet: null,
  not_measured: null,
  not_yet_calibrated: null,
  estimated: null,
  falling_behind: null,
  systems_per_server_at_least: false,
  beyond_measured: false,
  host_facts: { server_cores: 8, database_cores: 8, server_ram_bytes: 0, speed_ratio: 1 },
  queues: [
    { queue: "ingest", bottleneck: true, calibrated: true, actual_utilization: 0.42, forecast_utilization: 0.85, headroom: 0.15, scale_action: "scale_out", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
    { queue: "evaluation", bottleneck: false, calibrated: true, actual_utilization: 0.1, forecast_withheld: "not proven: the forecast has not passed its accuracy check", target: 0.6, target_measured: true, scale_action: "none", max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
    { queue: "evaluation:calc", bottleneck: false, calibrated: true, actual_utilization: 0.05, scale_action: "none", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
    { queue: "outbox", bottleneck: false, calibrated: false, actual_utilization: 0.01, scale_action: "none", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
  ],
  roles: null,
  basis: "install",
  basis_label: "at this install's load per system",
  plan: { servers: 1, server_cores: 2, database_cores: 1, database_pool_per_server: 4, fits: true, gaps: [] },
};

const types: SystemType[] = [
  { id: uuidFor("st-meeting"), name: "meeting", label: "Meeting", namespace: "builtin", official: true },
] as SystemType[];

const SIZE = "/platform/capacity:size";
let current!: ReturnType<typeof serve>;

// openWhatIf opens the dialog and waits for the system types it offers.
async function openWhatIf() {
  fireEvent.click(screen.getByRole("button", { name: "Sizing" }));
  const dialog = await screen.findByRole("dialog");
  await current.settle();
  return dialog;
}

// body is the read (null for a refusal); size is what the sizing answers.
async function mount(body: Capacity | null, size?: Capacity) {
  const server = serve({
    "/auth/me": viewer,
    "/platform/capacity": body ?? (() => reply({ title: "Forbidden", status: 403, detail: "forbidden" }, 403)),
    "/system-types": { system_types: types },
    ...(size ? { [`POST ${SIZE}`]: size } : {}),
  });
  window.history.pushState({}, "", "/web/platform/capacity");
  render(() => <SignedIn><PlatformCapacity /></SignedIn>, { base: "/web" });
  await server.settle();
  current = server;
  return server;
}

afterEach(() => {
  cleanup();
});

const row = (q: string) => document.querySelector(`[data-testid="queue"][data-queue="${q}"]`) as HTMLElement;

describe("PlatformCapacity page", () => {
  it("renders each queue with actual and forecast side by side, and marks the bottleneck", async () => {
    await mount(live);
    expect(screen.getAllByTestId("queue")).toHaveLength(4);
    const ingest = row("ingest");
    expect(within(ingest).getByTestId("actual-value")).toHaveTextContent("42%");
    expect(within(ingest).getByTestId("forecast-value")).toHaveTextContent("85%");
    expect(within(ingest).getByTestId("headroom")).toHaveTextContent("15%");
    expect(within(ingest).getByTestId("bottleneck")).toBeInTheDocument();
    expect(within(ingest).getByTestId("scale-action")).toHaveTextContent("Add workers or replicas");
    // Only the bottleneck is marked; a queue that needs nothing names no action.
    expect(screen.getAllByTestId("bottleneck")).toHaveLength(1);
    expect(within(row("evaluation")).queryByTestId("scale-action")).toBeNull();
    // A queue with no calibrated cost says so where its forecast would be.
    expect(within(row("outbox")).getByTestId("forecast-none")).toHaveTextContent("Not yet calibrated");
    // The live ceiling.
    expect(screen.getByTestId("ceiling-rate")).toHaveTextContent("1,234");
  });

  it("shows the evaluation queue's measured load and the reason in place of its forecast (#3613)", async () => {
    await mount(live);
    const evaluation = row("evaluation");
    expect(within(evaluation).getByTestId("actual-value")).toHaveTextContent("10%");
    expect(within(evaluation).getByTestId("forecast-withheld")).toHaveTextContent("not proven: the forecast has not passed its accuracy check");
    expect(within(evaluation).queryByTestId("forecast")).toBeNull();
    expect(within(evaluation).queryByTestId("forecast-none")).toBeNull();
    expect(within(evaluation).queryByTestId("headroom")).toBeNull();
    expect(within(evaluation).queryByTestId("keep-up")).toBeNull();
    expect(within(evaluation).getByTestId("target")).toHaveTextContent("Target 60%");
    // Another queue still shows its forecast and says nothing about a reason.
    expect(within(row("ingest")).queryByTestId("forecast-withheld")).toBeNull();
    expect(within(row("ingest")).getByTestId("forecast-value")).toHaveTextContent("85%");
  });

  it("shows the evaluation forecast as a range, its bar and headroom read from the high end (#3621)", async () => {
    const ranged: Capacity = {
      ...live,
      queues: live.queues!.map((q) =>
        q.queue === "evaluation"
          ? { ...q, forecast_withheld: undefined, forecast_utilization: 0.07, forecast_utilization_low: 0.02, forecast_utilization_high: 0.07, headroom: 0.53 }
          : q,
      ),
    };
    await mount(ranged);
    const evaluation = row("evaluation");
    expect(within(evaluation).getByTestId("forecast-value")).toHaveTextContent("2% to 7%");
    const meter = within(evaluation).getByRole("meter", { name: "Forecast" });
    expect(meter).toHaveAttribute("aria-valuenow", "7");
    expect(meter).toHaveAttribute("aria-valuetext", "2% to 7%");
    expect(within(evaluation).getByTestId("headroom")).toHaveTextContent("53%");
    expect(within(evaluation).queryByTestId("forecast-withheld")).toBeNull();
    // A queue with one figure is unchanged.
    expect(within(row("ingest")).getByTestId("forecast-value")).toHaveTextContent(/^85%$/);
    expect(within(row("ingest")).getByRole("meter", { name: "Forecast" })).not.toHaveAttribute("aria-valuetext");
    // The (i) says what the range is.
    expect(await tipOf(within(evaluation).getByRole("button", { name: /More about Evaluation/i }))).toMatch(/lowest and highest rates/);
  });

  it("says the evaluation forecast is hidden because it was measured on older evaluation code (#3620)", async () => {
    const why = "not current: measured on older evaluation code";
    await mount({ ...live, queues: live.queues!.map((q) => (q.queue === "evaluation" ? { ...q, forecast_withheld: why } : q)) });
    const evaluation = row("evaluation");
    expect(within(evaluation).getByTestId("forecast-withheld")).toHaveTextContent(`Forecast ${why}`);
    expect(within(evaluation).queryByTestId("forecast")).toBeNull();
    expect(within(evaluation).queryByTestId("headroom")).toBeNull();
  });

  it("shows the database pool and the server CPU the same way, and no calibrated reference (#3613)", async () => {
    const why = "not proven: the forecast has not passed its accuracy check";
    const hidden = (queue: string, actual: number) => ({ queue, bottleneck: false, calibrated: true, actual_utilization: actual, forecast_withheld: why, scale_action: "none" as const, target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false });
    await mount({
      ...live,
      ceiling: { bottleneck: "ingest", withheld: true, message: "not enough load" },
      queues: [...live.queues!, hidden("database_pool", 0.2), hidden("server_cpu", 0.3)],
      roles: [{ role: "database", cores: 0, cores_state: "not_proven", cores_reason: why, ram_bytes: 0, ram_state: "not_used", disk_bytes: 0, disk_state: "not_used" }],
      plan: { servers: 1, server_cores: 2, database_cores: 0, database_cores_reason: why, database_pool_per_server: 0, fits: true, gaps: [] },
    });
    for (const name of ["database_pool", "server_cpu"]) {
      expect(within(row(name)).getByTestId("actual-value")).toBeInTheDocument();
      expect(within(row(name)).getByTestId("forecast-withheld")).toHaveTextContent(why);
      expect(within(row(name)).queryByTestId("forecast")).toBeNull();
    }
    expect(screen.queryByTestId("ceiling-reference")).toBeNull();
    // The role table is Hardware, so Sizing names only the button and its panel.
    expect(within(screen.getByTestId("roles")).getByText("Hardware")).toBeInTheDocument();
    expect(screen.getAllByText("Sizing")).toHaveLength(1);
    const database = within(screen.getAllByTestId("role").find((r) => r.dataset.role === "database")!);
    expect(database.getByTestId("role-not-proven")).toHaveTextContent("Not proven");
    expect(screen.getByTestId("plan")).toHaveTextContent(`Database cores are ${why}.`);
  });

  it("says why the server's cores are left out, in the plan and the sizing table (#3613)", async () => {
    await mount({
      ...live,
      roles: [{ role: "server", cores: 0, cores_state: "not_proven", cores_reason: "not proven: the forecast has not passed its accuracy check", ram_bytes: 0, ram_state: "not_used", disk_bytes: 0, disk_state: "not_used" }],
      plan: { servers: 1, server_cores: 0, server_cores_reason: "not proven: the forecast has not passed its accuracy check", database_cores: 1, database_pool_per_server: 4, fits: true, gaps: [] },
    });
    const server = within(screen.getAllByTestId("role").find((r) => r.dataset.role === "server")!);
    expect(server.getByTestId("role-not-proven")).toHaveTextContent("Not proven");
    expect(server.getAllByRole("cell").map((c) => c.textContent)).toEqual(["server", "Not proven", "Not used", "Not used"]);
    expect(screen.getByTestId("plan")).toHaveTextContent("Run 1 server and a database with 1 core and a pool of 4 connections per server. Server cores are not proven: the forecast has not passed its accuracy check.");
    expect(screen.getByTestId("plan")).not.toHaveTextContent("0 cores");
  });

  it("shows the same reason in the sizing result (#3613)", async () => {
    await mount(live, live);
    const dialog = await openWhatIf();
    fireEvent.change(within(dialog).getByLabelText("System type"), { target: { value: "meeting" } });
    fireEvent.input(within(dialog).getByLabelText("Count"), { target: { value: "2" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Size it" }));
    const out = await within(dialog).findByTestId("whatif-result");
    const evaluation = out.querySelector('[data-testid="queue"][data-queue="evaluation"]') as HTMLElement;
    expect(within(evaluation).getByTestId("forecast-withheld")).toBeInTheDocument();
    expect(within(evaluation).queryByTestId("forecast")).toBeNull();
  });

  it("explains each queue on its (i): what it counts and what bounds it", async () => {
    await mount(live);
    const tip = within(row("ingest")).getByRole("button", { name: /More about Ingest/i });
    const text = await tipOf(tip);
    expect(text).toMatch(/counts samples/i);
    expect(text).toMatch(/bounded by/i);
  });

  it("labels the evaluations figure with where its rate came from", async () => {
    await mount(live);
    const card = screen.getByTestId("evaluations");
    expect(within(card).getByTestId("evaluations-sub")).toHaveTextContent("measured on this install");
    expect(card).toHaveTextContent("5,600");
    cleanup();
    await mount({ ...live, evaluations_per_second_label: "projected from this install's rate per system" });
    expect(within(screen.getByTestId("evaluations")).getByTestId("evaluations-sub")).toHaveTextContent("projected from this install's rate per system");
    cleanup();
    await mount({ ...live, evaluations_per_second_label: "upper bound, every sample counted" });
    expect(within(screen.getByTestId("evaluations")).getByTestId("evaluations-sub")).toHaveTextContent("upper bound, every sample counted");
  });

  it("says nothing of a rate where there is no figure", async () => {
    await mount({ ...live, evaluations_per_second: 0 });
    const card = screen.getByTestId("evaluations");
    expect(within(card).getByTestId("evaluations-none")).toBeInTheDocument();
    expect(within(card).queryByTestId("evaluations-sub")).toBeNull();
  });

  it("says how many systems one server holds, and takes no space when it cannot", async () => {
    await mount({ ...live, systems_per_server: 5530 });
    expect(screen.getByTestId("systems-per-server")).toHaveTextContent("5,530");
    cleanup();
    await mount(live);
    expect(screen.queryByTestId("systems-per-server")).toBeNull();
  });

  it("names a kind row in plain words, not its identifier", async () => {
    expect(kindLabel("component_calc")).toBe("Component calc rules");
    expect(queueName("evaluation:system_event")).toBe("System event rules");
    await mount({ ...live, queues: [...live.queues!, { queue: "evaluation:component_event", bottleneck: false, calibrated: true, actual_utilization: 0.03, scale_action: "none", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false }] });
    expect(within(row("evaluation:component_event")).getByText("Component event rules")).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/component_event/);
  });

  it("puts Sizing with the queues, with no band of its own above the cards", async () => {
    await mount(live);
    expect(within(screen.getByTestId("queues")).getByRole("button", { name: "Sizing" })).toBeInTheDocument();
  });

  it("below the utilization floor says there is not enough load, with the labelled reference", async () => {
    await mount({
      ...live,
      ceiling: { bottleneck: "ingest", withheld: true, message: "Ingest runs under 10% utilization.", reference_per_second: 900, reference_unit: "samples", reference_label: "calibrated reference" },
    });
    const c = screen.getByTestId("ceiling");
    expect(c).toHaveTextContent(/not enough load to estimate/i);
    expect(within(c).queryByTestId("ceiling-rate")).toBeNull();
    expect(within(c).getByTestId("ceiling-reference")).toHaveTextContent("900 samples per second, calibrated reference");
  });

  it("takes no space for a list with nothing on it, and lists each one that has", async () => {
    await mount(live);
    for (const id of ["not-measured", "not-forecast", "not-calibrated", "roles"]) expect(screen.queryByTestId(id)).toBeNull();
    cleanup();
    await mount({
      ...live,
      not_measured: ["worklist_pool", "outpost_poll"],
      not_forecast_yet: ["snmp.poll"],
      not_yet_calibrated: ["window class cost"],
    });
    // The server's keys read as plain names, never with their underscores.
    expect(within(screen.getByTestId("not-measured")).getByText("Worklist pool")).toBeInTheDocument();
    expect(within(screen.getByTestId("not-measured")).getByText("Outpost polls")).toBeInTheDocument();
    expect(screen.getByTestId("not-measured")).not.toHaveTextContent("_");
    expect(screen.getByTestId("not-measured")).toHaveTextContent("Not measured yet");
    expect(screen.getByTestId("not-forecast")).toHaveTextContent("Not forecast yet");
    expect(screen.getByTestId("not-calibrated")).toHaveTextContent("Not yet calibrated");
  });

  it("says what is not yet calibrated in plain grouped words, the exact keys behind a disclosure", async () => {
    await mount({ ...live, not_yet_calibrated: ["ingest", "server:ram:driver_task/https/30s", "server:ram:driver_task/https/5m0s", "server:base"] });
    const card = screen.getByTestId("not-calibrated");
    const groups = within(card).getAllByTestId("missing-group");
    expect(groups.map((g) => g.textContent)).toEqual([
      "Queue costs: Ingest",
      "Server memory: per driver task over HTTPS",
      "Idle footprint: Server",
    ]);
    // The raw keys are not on the card until asked for.
    expect(card).not.toHaveTextContent("server:ram:driver_task/https/30s");
    fireEvent.click(within(card).getByRole("button", { name: /exact keys/i }));
    expect(card).toHaveTextContent("server:ram:driver_task/https/30s");
  });

  it("submits the sizing body and renders the result in the same queue layout", async () => {
    const result: Capacity = {
      ...live,
      queues: [{ queue: "ingest", bottleneck: true, calibrated: true, forecast_utilization: 0.9, headroom: 0.1, scale_action: "scale_out", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false }],
      roles: [
        { role: "server", cores: 11, cores_state: "calibrated", ram_bytes: 2 * 1024 ** 3, ram_state: "calibrated", disk_bytes: 0, disk_state: "not_used" },
        { role: "outpost", cores: 3, cores_state: "calibrated", ram_bytes: 0, ram_state: "not_yet_calibrated", disk_bytes: 0, disk_state: "not_yet_calibrated" },
      ],
    };
    const fake = await mount(live, result);
    const dialog = await openWhatIf();
    fireEvent.change(within(dialog).getByLabelText("System type"), { target: { value: "meeting" } });
    fireEvent.input(within(dialog).getByLabelText("Count"), { target: { value: "230" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Size it" }));
    const out = await within(dialog).findByTestId("whatif-result");
    expect(within(out).getByTestId("forecast-value")).toHaveTextContent("90%");
    const [server, outpost] = within(out).getAllByTestId("role");
    expect(server).toHaveTextContent("2.0 GiB");
    // Cores read as whole numbers on every row, and a figure the role never
    // uses says so rather than leaving the cell blank.
    expect(server.querySelectorAll("td")[1]).toHaveTextContent(/^11$/);
    expect(outpost.querySelectorAll("td")[1]).toHaveTextContent(/^3$/);
    expect(within(server).getByTestId("role-not-used")).toHaveTextContent("Not used");
    expect(fake.callsTo("POST", SIZE).map((c) => c.body)).toEqual([{ systems_by_type: { meeting: 230 }, basis: "install" }]);
    // The result names the load per system it was sized at.
    expect(within(out).getByTestId("whatif-basis")).toHaveTextContent("Sized at this install's load per system.");
    // No actual in a sizing: the queue draws one bar.
    expect(within(out).queryByTestId("actual")).toBeNull();
  });

  it("sizes at the bench's corporate load when that basis is chosen, and says so", async () => {
    const result: Capacity = { ...live, basis: "bench", basis_label: "at the bench's corporate load per system", roles: [] };
    const server = await mount(live, result);
    const dialog = await openWhatIf();
    // This install's load is the default.
    expect(within(dialog).getByRole("radio", { name: "This install's load" })).toBeChecked();
    fireEvent.click(within(dialog).getByRole("radio", { name: "The bench's corporate load" }));
    fireEvent.change(within(dialog).getByLabelText("System type"), { target: { value: "meeting" } });
    fireEvent.input(within(dialog).getByLabelText("Count"), { target: { value: "500" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Size it" }));
    const out = await within(dialog).findByTestId("whatif-result");
    expect(within(out).getByTestId("whatif-basis")).toHaveTextContent("Sized at the bench's corporate load per system.");
    expect(server.callsTo("POST", SIZE).map((c) => c.body)).toEqual([{ systems_by_type: { meeting: 500 }, basis: "bench" }]);
  });

  it("puts a growing backlog first, and says where each queue cannot keep up and falls late", async () => {
    await mount({
      ...live,
      falling_behind: ["evaluation"],
      estimated: ["ingest", "server_cpu:target", "speed_ratio"],
      host_facts: { server_cores: 8, database_cores: 8, server_ram_bytes: 0, speed_ratio: 1 },
      queues: [
        { queue: "evaluation", bottleneck: true, calibrated: true, forecast_utilization: 0.4, headroom: 0.15, scale_action: "none", basis: "serial",
          target: 0.5525, target_measured: true, max_measured: true, full_at_least: false, late_at_least: false, scale_at: 0.5525, full_at_systems: 10859, late_at_systems: 5999, backlog_growing: true, backlog_per_second: 13 },
        { queue: "sweep", bottleneck: false, calibrated: true, forecast_utilization: 0.1, scale_action: "none", basis: "serial", counted_in: "evaluation", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
        { queue: "ingest", bottleneck: false, calibrated: true, forecast_utilization: 0.02, scale_action: "none", basis: "estimated", target: 0.7, target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false },
      ],
    });
    expect(screen.getByTestId("falling-behind")).toHaveTextContent("Evaluation is falling behind now");
    const rows = screen.getAllByTestId("queue");
    expect(within(rows[0]).getByTestId("backlog-growing")).toHaveTextContent("Falling behind");
    const limit = within(rows[0]).getByTestId("queue-limit");
    expect(limit).toHaveTextContent("On time to 5,999; can't keep up at 10,859 systems. Target 55%");
    expect(limit.tagName).toBe("P");
    expect(limit.parentElement).toBe(rows[0]);
    expect(within(limit).getByTestId("keep-up")).toBeInTheDocument();
    expect(within(rows[0]).queryByTestId("max-measured")).toBeNull();
    expect(within(rows[2]).getByTestId("target")).toHaveTextContent("Target 70% (fallback)");
    expect(within(rows[1]).queryByTestId("queue-limit")).toBeNull();
    expect(within(rows[1]).getByTestId("counted-in")).toHaveTextContent("Part of evaluation");
    expect(within(rows[1]).queryByTestId("keep-up")).toBeNull();
    // The explanation lives in the row's tip, not inline.
    fireEvent.focus(within(rows[0]).getByRole("button", { name: /Evaluation/ }));
    expect(await screen.findByText(/measured on the bench\./)).toBeInTheDocument();
    expect(within(rows[2]).getByTestId("queue-estimated")).toBeInTheDocument();
    expect(screen.getByTestId("estimated")).toHaveTextContent("Server CPU target (a fallback)");
    expect(screen.getByTestId("host-facts")).toHaveTextContent("8 server cores");
  });

  it("never claims a fleet larger than the bench measured", async () => {
    await mount({ ...live, systems_per_server: 12000, systems_per_server_at_least: true, measured_up_to: 12000, beyond_measured: true });
    expect(screen.getByTestId("systems-per-server")).toHaveTextContent("At least 12,000");
    expect(screen.getByTestId("systems-per-server-sub")).toHaveTextContent("the largest fleet the bench has measured");
    expect(screen.getByTestId("beyond-measured")).toHaveTextContent("larger than the 12,000 systems the bench has measured");
  });

  it("gives the deployment that fits, and says plainly what adding servers cannot fix", async () => {
    await mount({
      ...live,
      roles: [{ role: "database", cores: 2, cores_state: "calibrated", ram_bytes: 0, ram_state: "not_used", disk_bytes: 560 * 1024 ** 3, disk_state: "calibrated",
        disk_full_after_days: 730, disk_bytes_per_day: 16 * 1024 ** 3,
        disk_lanes: [{ lane: "metric", days: 14, bytes_per_day: 1, bytes: 1 }, { lane: "property", days: 90, bytes_per_day: 1, bytes: 1 }, { lane: "trend", days: 730, bytes_per_day: 1, bytes: 1 }] }],
      plan: { servers: 3, server_cores: 4, database_cores: 2, database_pool_per_server: 4, fits: false,
        gaps: [{ queue: "evaluation", forecast: 0.96, workers_needed: 2, workers_now: 1, why: "Adding servers does not bring it under 50%." }] },
    });
    expect(screen.getByTestId("plan")).toHaveTextContent("Run 3 servers with 4 cores each, and a database with 2 cores and a pool of 4 connections per server.");
    expect(screen.getByTestId("plan-gap")).toHaveTextContent("Evaluation needs 2 workers to run under its target and has 1. Adding servers does not bring it under 50%.");
    // The disk says when it reaches its figure, not as if it were there today.
    expect(screen.getByTestId("disk-when")).toHaveTextContent("after 730 days");
    expect(screen.getByTestId("disk-note")).toHaveTextContent("once every lane holds its full retention (metric 14 days, property 90 days, trend 730 days)");
    expect(screen.getByTestId("disk-note")).toHaveTextContent("It grows about 16 GiB a day at first.");
  });

  it("names the machine the sizing costs were measured on, and says when it is not this one", async () => {
    await mount({
      ...live,
      roles: [{ role: "server", cores: 4, cores_state: "calibrated", ram_bytes: 0, ram_state: "not_used", disk_bytes: 0, disk_state: "not_used" }],
      cost_hosts: [
        { name: "8 cores, 16 GiB", cores: 8, ram_bytes: 16 * 1024 ** 3, same_as_this_host: false },
        { name: "4 cores, 8 GiB", cores: 4, ram_bytes: 8 * 1024 ** 3, same_as_this_host: true },
      ],
    });
    const note = screen.getByTestId("cost-hosts");
    expect(note).toHaveTextContent("Costs measured on 8 cores, 16 GiB (another machine than this server) and 4 cores, 8 GiB (this server's kind).");
  });

  it("reads an uncalibrated sizing figure as not yet calibrated, never a number", async () => {
    const result: Capacity = {
      ...live,
      queues: [{ queue: "ingest", bottleneck: true, calibrated: true, forecast_utilization: 0.9, headroom: 0.1, scale_action: "scale_out", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false }],
      roles: [
        { role: "server", cores: 4, cores_state: "calibrated", ram_bytes: 0, ram_state: "not_yet_calibrated", disk_bytes: 0, disk_state: "not_used" },
        { role: "database", cores: 1, cores_state: "not_yet_calibrated", ram_bytes: 0, ram_state: "not_used", disk_bytes: 0, disk_state: "not_yet_calibrated" },
      ],
    };
    await mount(live, result);
    const dialog = await openWhatIf();
    fireEvent.change(within(dialog).getByLabelText("System type"), { target: { value: "meeting" } });
    fireEvent.input(within(dialog).getByLabelText("Count"), { target: { value: "2" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Size it" }));
    const out = await within(dialog).findByTestId("whatif-result");
    const cell = (role: string) => within(within(out).getAllByTestId("role").find((r) => r.dataset.role === role)!);
    const server = cell("server");
    expect(server.getAllByRole("cell").map((c) => c.textContent)).toEqual(["server", "4", "Not yet calibrated", "Not used"]);
    expect(cell("database").getAllByRole("cell").map((c) => c.textContent)).toEqual(["database", "Not yet calibrated", "Not used", "Not yet calibrated"]);
    expect(out).not.toHaveTextContent("0 B");
    expect(within(dialog).getAllByPlaceholderText("Same as now")).toHaveLength(2);
  });

  it("keeps the count field and its focus while a number is typed one key at a time", async () => {
    await mount(live);
    const dialog = await openWhatIf();
    fireEvent.change(within(dialog).getByLabelText("System type"), { target: { value: "meeting" } });
    const count = within(dialog).getByLabelText("Count") as HTMLInputElement;
    count.focus();
    // Type as a person does: each key lands on the field that has focus.
    for (const ch of "500") {
      const el = document.activeElement as HTMLInputElement;
      el.value += ch;
      fireEvent.input(el);
    }
    expect(count.isConnected).toBe(true);
    expect(document.activeElement).toBe(count);
    expect(within(dialog).getByLabelText("Count")).toHaveValue("500");
    expect(within(dialog).getByLabelText("System type")).toHaveValue("meeting");
  });

  it("names the missing field and sends nothing when the sizing is incomplete", async () => {
    const server = await mount(live);
    const dialog = await openWhatIf();
    fireEvent.click(within(dialog).getByRole("button", { name: "Size it" }));
    await waitFor(() => expect(dialog).toHaveTextContent(/at least one system type/i));
    expect(server.calls.filter((c) => c.method === "POST")).toEqual([]);
  });

  it("on a refusal says the page needs a fleet-wide platform read, as a warning", async () => {
    await mount(null);
    const refusal = await screen.findByRole("alert");
    expect(refusal).toHaveTextContent(/fleet-wide platform read/);
    expect(refusal.className).toContain("alert-warning");
    expect(screen.queryByText(/Loading capacity/)).toBeNull();
    expect(screen.queryByTestId("capacity")).toBeNull();
  });
});

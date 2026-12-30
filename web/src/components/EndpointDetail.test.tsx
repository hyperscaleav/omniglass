import { describe, it, expect, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "../testing/render";
import EndpointDetail from "./EndpointDetail";
import ReachabilityPanel from "./ReachabilityPanel";
import { endpointBlade } from "./endpointBlades";
import { BladeEditContext, BladesContext, createEditSlot, type BladeController } from "../lib/blades";
import { type Endpoint } from "../lib/endpoints";
import { type Driver } from "../lib/drivers";
import { type Reachability } from "../lib/reachability";
import { type Me } from "../lib/auth";
import { ENDPOINT_FIELDS } from "../lib/endpoint_detail";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";
import { tipOf } from "../testing/tip";

// EndpointDetail (#2436): the drawer never shows less than the page, because
// the page's expanded row and the drawer render this one body.

const cid = uuidFor("ed-comp");
const eid = uuidFor("ed-ssh");
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const now = ago(0);
const me: Me = { user: { id: "op", kind: "person" }, permissions: ["*:read", "endpoint:run"], grants: [] };

const driver: Driver = {
  id: uuidFor("ed-driver"), name: "panel-ssh", label: "Panel SSH", namespace: "builtin", official: true, version: "1.4.0",
  spec: {
    version: 1, transport: "ssh",
    inputs: [
      { name: "host", kind: "string", required: true },
      { name: "port", kind: "number", default: "22" },
      { name: "login", kind: "secret", secret_type: "ssh-login", required: true },
    ],
    polls: [{ name: "status", schedule: { every: "30s" }, request: {}, emits: [{ name: "cpu-load", extract: {} }, { name: "packet-loss", extract: {} }] }],
  },
};
const ep: Endpoint = {
  id: eid, name: "ssh", label: "Panel shell", transport: "ssh", component: "panel-1", component_id: cid, outpost: "edge-hq",
  params: { target: "10.0.0.5", port: 22 }, driver: "panel-ssh", driver_id: driver.id,
  inputs: { host: "10.0.0.5", port: "22", login: "sim-panel-login" }, out_of_band: true,
};
const reach: Reachability = {
  component: "panel-1",
  endpoints: [{
    id: eid, endpoint: "ssh", label: "Panel shell", transport: "ssh", address: "10.0.0.5:22", outpost: "edge-hq", last_seen: now,
    reachability: { value: "up", ts: now },
    session: { state: "up", ts: now },
    gate_reasons: [{ kind: "disrupted", since: now, source: "command-7" }],
    layers: [
      { layer: "ping", check: "icmp-reachable", value: "up", ts: now },
      { layer: "port", check: "tcp-open", value: "open", ts: now },
    ],
    history: [{ ts: ago(600_000), value: "up" }],
  }],
};
const metrics = [
  { data_type: "float", from_contract: true, instance: "ssh", instance_count: 1, is_sampled: true, metric_type_id: "m1", metric_type_name: "cpu-load", required: false, unit: "percent", value: 12.5, sample_value: 12.5 },
  { data_type: "float", from_contract: true, instance: "ssh", instance_count: 1, is_sampled: true, metric_type_id: "m2", metric_type_name: "packet-loss", required: false, unit: "ratio", value: 0.04, sample_value: 0.04 },
];

// What the API answers: the endpoint, its driver, its reachability and metrics.
function api(over: Record<string, unknown> = {}) {
  return serve({
    "/auth/me": me,
    "/endpoints": { endpoints: [ep] },
    "/drivers": { drivers: [driver] },
    "/metric-types": { metric_types: [] },
    "/components/{name}/reachability": reach,
    "/components/{name}/metrics": { metrics },
    "/components/{name}/properties": { properties: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/outposts": { outposts: [] },
    ...over,
  });
}

async function mountDrawer(over: Record<string, unknown> = {}) {
  const server = api(over);
  const slot = createEditSlot();
  const blades = { pop: () => {} } as unknown as BladeController;
  const r = render(() => (
    <BladesContext value={blades}>
      <BladeEditContext value={slot}>
        <endpointBlade.Body id={eid} />
      </BladeEditContext>
    </BladesContext>
  ));
  await server.settle();
  return r;
}

async function mountRow() {
  const server = api();
  const r = render(() => (
    <ReachabilityPanel name={cid} />
  ));
  await server.settle();
  fireEvent.click(screen.getByRole("button", { expanded: false }));
  await server.settle();
  return r;
}

const fields = (root: ParentNode) => [...root.querySelectorAll("[data-field]")].map((n) => (n as HTMLElement).dataset.field!);

afterEach(cleanup);

// #3514: an endpoint with no pin is collected by what its component and
// locations bind, and the row says where that was set.
describe("EndpointDetail collector", () => {
  const collectedBy = () => within(document.querySelector('[data-field="identity"]') as HTMLElement).getByText("Collected by").parentElement!.textContent;
  const inheriting = { ...ep, outpost: undefined, collected_by: "outpost", placement: { outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" } };

  it("names the inherited collector and where it was set", async () => {
    const server = api({ "/endpoints": { endpoints: [inheriting] } });
    render(() => <EndpointDetail id={eid} host="blade" />);
    await server.settle();
    expect(collectedBy()).toContain("outpost-a");
    expect(collectedBy()).not.toContain("set at");
    expect(await tipOf(screen.getByText("outpost-a"))).toBe("Set at Campus A");
  });

  it("names where it was set by the owner's display name, not its address", async () => {
    const at = { ...inheriting, placement: { outpost: "outpost-a", source: "location", source_id: uuidFor("ed-hq"), source_name: "hq", source_label: "Headquarters" } };
    const server = api({ "/endpoints": { endpoints: [at] } });
    render(() => <EndpointDetail id={eid} host="blade" />);
    await server.settle();
    expect(await tipOf(screen.getByText("outpost-a"))).toBe("Set at Headquarters");
  });

  it("says the server is the default when nothing is bound", async () => {
    const server = api({ "/endpoints": { endpoints: [{ ...inheriting, collected_by: "server", placement: { source: "default" } }] } });
    render(() => <EndpointDetail id={eid} host="blade" />);
    await server.settle();
    expect(collectedBy()).toContain("the server");
    expect(await tipOf(screen.getByText("the server"))).toBe("The default");
  });

  it("says a pin is the endpoint's own", async () => {
    const server = api({ "/endpoints": { endpoints: [{ ...ep, placement: { outpost: "edge-hq", source: "pin" } }] } });
    render(() => <EndpointDetail id={eid} host="blade" />);
    await server.settle();
    expect(collectedBy()).toContain("edge-hq");
    expect(await tipOf(screen.getByText("edge-hq"))).toBe("Pinned on this endpoint");
  });
});

// #3504: an endpoint nothing has probed has no reachability, and its ladder
// must not call that down.
describe("EndpointDetail never probed", () => {
  it("does not read down in the reach ladder", async () => {
    const never = { ...reach.endpoints[0], reachability: null, session: undefined, gate_reasons: undefined, last_seen: undefined, layers: [], history: [], pending: "no-outpost" };
    const server = api({ "/components/{name}/reachability": { component: "panel-1", endpoints: [never] } });
    render(() => <EndpointDetail id={eid} host="blade" />);
    await server.settle();
    const ladder = document.querySelector('[data-field="ladder"]') as HTMLElement;
    expect(ladder.textContent).not.toMatch(/endpoint down/);
    expect(ladder.textContent).toMatch(/not probed yet/);
  });
});

describe("EndpointDetail", () => {
  it("renders every field id in the drawer and in the expanded row, the same ones", async () => {
    const d = await mountDrawer();
    const drawer = fields(d.container);
    d.unmount();
    const r = await mountRow();
    const row = fields(r.container);
    expect(row).toEqual(drawer);
    expect([...row].sort()).toEqual([...ENDPOINT_FIELDS].sort());
  });

  it("states the driver as a link into its drawer, with its version", async () => {
    await mountDrawer();
    const link = within(document.querySelector('[data-field="driver"]') as HTMLElement).getByRole("link", { name: "panel-ssh" });
    expect(link.getAttribute("href")).toBe("/drivers?open=panel-ssh");
    expect(screen.getByText("v1.4.0")).toBeTruthy();
  });

  it("shows availability with the uptime figure and the rungs with their times", async () => {
    await mountDrawer();
    expect(within(document.querySelector('[data-field="availability"]') as HTMLElement).getByText(/% up/)).toBeTruthy();
    const ladder = document.querySelector('[data-field="ladder"]') as HTMLElement;
    expect(within(ladder).getByText("icmp-reachable")).toBeTruthy();
    expect(ladder.textContent).toMatch(/(?<!\d)0s ago/);
    expect(ladder.textContent).not.toMatch(/[1-9]\d*s ago/);
  });

  it("lists held gate reasons beside the session", async () => {
    await mountDrawer();
    const reasons = screen.getByTestId("gate-reasons");
    expect(reasons.textContent).toMatch(/disrupted/);
    expect(reasons.textContent).toMatch(/held since/);
  });

  it("gives parameters and inputs their provenance, and the secret as a name only", async () => {
    await mountDrawer();
    const inputs = document.querySelector('[data-field="inputs"]') as HTMLElement;
    expect(inputs.textContent).toMatch(/port.*22.*driver default/);
    expect(inputs.textContent).toMatch(/host.*10\.0\.0\.5.*set on this endpoint/);
    expect((document.querySelector('[data-field="parameters"]') as HTMLElement).textContent).toMatch(/derived from inputs/);
    const secrets = document.querySelector('[data-field="secrets"]') as HTMLElement;
    expect(within(secrets).getByText("sim-panel-login")).toBeTruthy();
  });

  it("marks a deleted secret where the inputs and the secrets are listed", async () => {
    await mountDrawer({ "/endpoints": { endpoints: [{ ...ep, inputs: { host: "10.0.0.5", port: "22" }, secrets: [{ input: "login", state: "deleted" }] }] } });
    for (const field of ["inputs", "secrets"]) {
      expect(within(document.querySelector(`[data-field="${field}"]`) as HTMLElement).getByText("deleted")).toBeTruthy();
    }
  });

  it("says the endpoint is out of band", async () => {
    await mountDrawer();
    expect((document.querySelector('[data-field="out-of-band"]') as HTMLElement).textContent).toMatch(/management path/);
  });

  it("draws each poll with its interval and last read, and the poll test beside it", async () => {
    await mountDrawer();
    const row = screen.getByTestId("poll-row");
    expect(row.textContent).toMatch(/status/);
    expect(row.textContent).toMatch(/every 30s/);
    expect(row.textContent).toMatch(/read 2 of 2 values/);
    expect(row.textContent).toMatch(/cpu-load 12\.5 percent/);
    // A ratio reads as a percent, through the one formatter (#3089, #3096).
    expect(row.textContent).toMatch(/packet-loss 4%/);
    expect(row.textContent).not.toMatch(/0\.04/);
    expect(screen.getByTestId("poll-test")).toBeTruthy();
  });

  it("collapses a long section to its one-line summary and opens it again", async () => {
    await mountDrawer();
    const params = document.querySelector('[data-field="parameters"]') as HTMLElement;
    const trigger = within(params).getByRole("button");
    expect(trigger.textContent).toMatch(/Parameters/);
    expect(trigger.textContent).toMatch(/2 · target, port/);
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(trigger);
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(trigger.textContent).toMatch(/2 · target, port/);
  });

  it("says so when the endpoint is gone", async () => {
    const server = api({ "/endpoints": { endpoints: [] } });
    render(() => (
      <EndpointDetail id={eid} host="blade" />
    ));
    await server.settle();
    expect(screen.getByText(/no longer available/)).toBeTruthy();
  });
});

describe("the endpoint row", () => {
  it("lights the whole row on hover, not the toggle alone", async () => {
    const server = api();
    render(() => (
      <ReachabilityPanel name={cid} />
    ));
    await server.settle();
    const toggle = screen.getByRole("button", { expanded: false });
    expect(toggle.className).not.toMatch(/hover:bg/);
    expect((toggle.parentElement as HTMLElement).className).toMatch(/hover:bg-base-content\/5/);
  });
});

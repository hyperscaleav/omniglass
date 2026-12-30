import { revalidate as refetch } from "@solidjs/router";
import { describe, it, expect } from "vitest";
import { render, fireEvent, flush, screen, waitFor } from "../testing/render";
import { CreateEndpointForm, endpointBlade, endpointCreateBlade } from "./endpointBlades";
import BladeStack from "./BladeStack";
import { BladeEditContext, BladesContext, createBladeController, createEditSlot, type BladeController, type BladeDef } from "../lib/blades";
import { type Driver } from "../lib/drivers";
import { type Transport } from "../lib/endpoints";
import { type Me } from "../lib/auth";
import { type Reachability } from "../lib/reachability";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Table, type Req } from "../testing/server";

// The endpoint create form's two faces (#813): Probe posts a transport, Attach
// posts a driver plus its inputs. These pin the mode-dependent payload branch
// (the review's finding lived here) and the driver-switch input reset.

const transports: Transport[] = [
  { name: "icmp", description: "", held: false, built: true },
  { name: "tcp", description: "", held: false, built: true },
  { name: "snmp", description: "", held: true, built: false },
];
const drivers: Driver[] = [
  {
    id: uuidFor("snmp-generic"), name: "snmp-generic", label: "Generic SNMP", namespace: "builtin", official: true,
    spec: { version: 1, transport: "snmp", inputs: [
      { name: "host", kind: "string", required: true },
      { name: "community", kind: "secret", secret_type: "snmp-community", required: true },
    ], polls: [] },
  },
  {
    id: uuidFor("line-proto"), name: "line-proto", label: "Line Proto", namespace: "builtin", official: true,
    spec: { version: 1, transport: "tcp", inputs: [
      { name: "host", kind: "string", required: true },
      { name: "channel", kind: "string" },
    ], polls: [] },
  },
];

async function mount(routes: Table = {}) {
  const server = serve({
    "/auth/me": { user: { id: "u-root", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] },
    "/transports": { transports },
    "/drivers": { drivers },
    "/components": { components: [{ id: uuidFor("amp-1"), name: "amp-1", label: "Amp 1" }] },
    "/outposts": { outposts: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    ...routes,
  });
  const slot = createEditSlot();
  render(() => (
    <BladeEditContext value={slot}>
      <CreateEndpointForm component="amp-1" onCreated={() => {}} />
    </BladeEditContext>
  ));
  await server.settle();
  // The form binds its primary action on the blade footer slot; invoke it the
  // way the footer button would.
  return { server, submit: () => slot.primary?.()?.onClick() };
}

describe("CreateEndpointForm", () => {
  // The outposts list takes a fleet-wide grant (#4376): a location-scoped editor
  // holds outpost:read through *:read, and the server still refuses them.
  it("asks for no outpost list when the editor has no fleet-wide outpost read", async () => {
    const { server } = await mount({ "/auth/me": { user: { id: "u-hq", kind: "person" }, permissions: ["*:read", "endpoint:create"], fleet_permissions: [], grants: [] } });
    expect(server.callsTo("GET", "/outposts")).toEqual([]);
    expect(screen.getByRole("option", { name: "The server (pinned)" })).toBeTruthy();
  });

  it("probe mode posts a transport and no driver/inputs", async () => {
    const bodies: unknown[] = [];
    const { submit } = await mount({
      "POST /endpoints": (req: Req) => {
        bodies.push(req.body);
        return { id: uuidFor("e1"), name: "tcp", transport: "tcp" };
      },
    });
    // Probe is the default face; a target makes it a full create.
    const target = screen.getByPlaceholderText("10.0.0.1:22") as HTMLInputElement;
    fireEvent.input(target, { target: { value: "10.0.0.9:22" } });
    submit();
    await waitFor(() => expect(bodies.length).toBe(1));
    const body = bodies[0] as Record<string, unknown>;
    expect(body.transport).toBe("icmp"); // the built-transport default
    expect(body.driver).toBeUndefined();
    expect(body.inputs).toBeUndefined();
    expect(body.params).toEqual({ target: "10.0.0.9:22" });
  });

  it("names what an endpoint with no pin inherits, and the server's pin apart from it (#3513, #3514)", async () => {
    const bodies: unknown[] = [];
    const { submit } = await mount({
      "POST /endpoints": (req: Req) => {
        bodies.push(req.body);
        return { id: uuidFor("e1"), name: "tcp", transport: "tcp" };
      },
    });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect(select.options[0].textContent).toBe("Use what it inherits: the server"));
    expect([...select.options].map((o) => o.textContent)).toEqual(["Use what it inherits: the server", "The server (pinned)"]);
    fireEvent.input(screen.getByPlaceholderText("10.0.0.1:22"), { target: { value: "10.0.0.9:22" } });
    fireEvent.change(select, { target: { value: "@server" } });
    submit();
    await waitFor(() => expect(bodies.length).toBe(1));
    const body = bodies[0] as Record<string, unknown>;
    expect(body.outpost).toBeUndefined();
    expect(body.pinned_to_server).toBe(true);
  });

  it("attach mode posts a driver and its inputs, no transport/params", async () => {
    const bodies: unknown[] = [];
    const { submit } = await mount({
      "POST /endpoints": (req: Req) => {
        bodies.push(req.body);
        return { id: uuidFor("e2"), name: "snmp", transport: "snmp", driver: "snmp-generic" };
      },
    });
    fireEvent.click(screen.getByText("Attach a driver"));
    // Pick the SNMP driver, fill its two inputs.
    const driverSel = screen.getByLabelText("Driver") as HTMLSelectElement;
    fireEvent.change(driverSel, { target: { value: "snmp-generic" } });
    await waitFor(() => screen.getByLabelText(/community/i));
    fireEvent.input(screen.getByLabelText(/^host/i), { target: { value: "10.0.0.5" } });
    fireEvent.input(screen.getByLabelText(/community/i), { target: { value: "lab-community" } });
    submit();
    await waitFor(() => expect(bodies.length).toBe(1));
    const body = bodies[0] as Record<string, unknown>;
    expect(body.driver).toBe("snmp-generic");
    expect(body.inputs).toEqual({ host: "10.0.0.5", community: "lab-community" });
    expect(body.transport).toBeUndefined();
    expect(body.params).toBeUndefined();
  });

  // Such a driver has no endpoint, so the server refuses the attach (#3633).
  it("offers no driver that only receives pushes", async () => {
    await mount({ "/drivers": { drivers: [...drivers, { ...drivers[0], id: uuidFor("booking-push"), name: "booking-push", label: "Booking Push", spec: { version: 1 } }] } });
    fireEvent.click(screen.getByText("Attach a driver"));
    const select = screen.getByLabelText("Driver") as HTMLSelectElement;
    await waitFor(() => expect([...select.options].map((o) => o.value)).toEqual(["", "snmp-generic", "line-proto"]));
  });

  it("switching drivers clears an input the new driver does not declare", async () => {
    const bodies: unknown[] = [];
    const { submit } = await mount({
      "POST /endpoints": (req: Req) => {
        bodies.push(req.body);
        return { id: uuidFor("e3"), name: "tcp", transport: "tcp", driver: "line-proto" };
      },
    });
    fireEvent.click(screen.getByText("Attach a driver"));
    const driverSel = screen.getByLabelText("Driver") as HTMLSelectElement;
    // Pick SNMP, type its community, then switch to the line driver (no community).
    fireEvent.change(driverSel, { target: { value: "snmp-generic" } });
    await waitFor(() => screen.getByLabelText(/community/i));
    fireEvent.input(screen.getByLabelText(/community/i), { target: { value: "secret-ref" } });
    fireEvent.change(driverSel, { target: { value: "line-proto" } });
    await waitFor(() => screen.getByLabelText(/channel/i));
    fireEvent.input(screen.getByLabelText(/^host/i), { target: { value: "10.0.0.7" } });
    submit();
    await waitFor(() => expect(bodies.length).toBe(1));
    const body = bodies[0] as Record<string, unknown>;
    // No leftover community key from the first driver.
    expect(body.inputs).toEqual({ host: "10.0.0.7" });
  });
});

// The create blade swaps itself for the new endpoint's blade (#3957). It did
// a pop and a push in one step, and a push read the stack as it was before the
// pop, so the filled-in form stayed open beneath the new endpoint and could be
// sent a second time. This runs the real form on the real stack.
describe("endpoint create blade, once the endpoint exists", () => {
  it("is gone, and closing the endpoint leaves the page it opened from", async () => {
    const created = { id: uuidFor("e9"), name: "snmp", transport: "snmp", driver: "snmp-generic", component: "amp-1", component_id: uuidFor("amp-1"), params: { target: "10.0.0.5:161" }, inputs: { host: "10.0.0.5", community: "lab-community" }, driver_id: uuidFor("snmp-generic") };
    let posts = 0;
    const server = serve({
      "/transports": { transports },
      "/drivers": { drivers },
      "/components": { components: [{ id: uuidFor("amp-1"), name: "amp-1", label: "Amp 1" }] },
      "/outposts": { outposts: [] },
      "/auth/me": () => reply({ detail: "not signed in" }, 401),
      "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
      "/components/{name}/reachability": { component: "amp-1", endpoints: [] },
      "/components/{name}/metrics": { metrics: [] },
      "/components/{name}/properties": { properties: [] },
      "/endpoints": { endpoints: [created] },
      "POST /endpoints": () => {
        posts++;
        return created;
      },
    });
    const blades = createBladeController();
    const page: BladeDef = { Title: () => <span>Amp page</span>, Body: () => <p>the component</p> };
    render(() => (
      <BladesContext value={blades}>
        <BladeStack controller={blades} registry={{ page, "endpoint-create": endpointCreateBlade, endpoint: endpointBlade }} />
      </BladesContext>
    ));
    blades.push({ kind: "page", id: "amp-1" });
    flush();
    blades.push({ kind: "endpoint-create", id: "amp-1" });
    await server.settle();
    fireEvent.click(await screen.findByText("Attach a driver"));
    fireEvent.change(screen.getByLabelText("Driver"), { target: { value: "snmp-generic" } });
    await waitFor(() => screen.getByLabelText(/community/i));
    fireEvent.input(screen.getByLabelText(/^host/i), { target: { value: "10.0.0.5" } });
    fireEvent.input(screen.getByLabelText(/community/i), { target: { value: "lab-community" } });
    fireEvent.click(screen.getByRole("button", { name: "Attach driver" }));

    await waitFor(() => expect(blades.stack().map((r) => r.kind)).toEqual(["page", "endpoint"]));
    expect(posts).toBe(1);
    expect(screen.queryByText("New endpoint")).toBeNull();
    expect(screen.queryByLabelText(/community/i)).toBeNull();
    blades.pop();
    await waitFor(() => expect(blades.stack().map((r) => r.kind)).toEqual(["page"]));
    expect(screen.queryByText("New endpoint")).toBeNull();
  });
});

// The edit blade on a driver-attached endpoint (#1061 ruling): its inputs (the
// host, the port, an attached secret's reference) edit in place, and only the
// ones changed are sent; no re-attach.
describe("endpoint edit blade, driver-attached", () => {
  const telnet: Driver = {
    id: uuidFor("newtron-nvp-telnet"), name: "newtron-nvp-telnet", label: "Newtron NVP over Telnet", namespace: "builtin", official: true,
    spec: { version: 1, transport: "telnet", inputs: [
      { name: "host", kind: "string", required: true },
      { name: "port", kind: "number", default: "23" },
      { name: "login", kind: "secret", secret_type: "basic-auth", required: true },
    ], polls: [] },
  };
  const row = {
    id: uuidFor("ep-t"), name: "telnet", transport: "telnet", component: "panel-1", component_id: uuidFor("panel-1"),
    params: { target: "10.0.0.5:2399" }, driver: "newtron-nvp-telnet", driver_id: uuidFor("newtron-nvp-telnet"),
    inputs: { host: "10.0.0.5", port: "2399", login: "panel-login" },
  };

  async function mountEdit(routes: Table = {}) {
    const server = serve({
      "/endpoints": { endpoints: [row] },
      "/drivers": { drivers: [telnet] },
      "/auth/me": { user: { id: "op", kind: "person" }, permissions: ["*:read", "endpoint:update"], fleet_permissions: ["*:read"], grants: [] },
      "/components/{name}/reachability": { component: "panel-1", endpoints: [] },
      "/components/{name}/metrics": { metrics: [] },
      "/components/{name}/properties": { properties: [] },
      "/outposts": { outposts: [] },
      "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
      ...routes,
    });
    const slot = createEditSlot();
    const blades = { pop: () => {} } as unknown as BladeController;
    render(() => (
      <BladesContext value={blades}>
        <BladeEditContext value={slot}>
          <endpointBlade.Body id={row.id} />
        </BladeEditContext>
      </BladesContext>
    ));
    await server.settle();
    slot.begin();
    return slot;
  }

  it("sends only the inputs changed, in place", async () => {
    const bodies: unknown[] = [];
    const slot = await mountEdit({
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    const port = (await screen.findByLabelText("port")) as HTMLInputElement;
    expect(port.value).toBe("2399");
    fireEvent.input(port, { target: { value: "23" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ inputs: { port: "23" } });
    expect(screen.queryByText(/re-attach/i)).toBeNull();
  });

  it("marks a deleted secret, and leaves its input blank to pick another", async () => {
    await mountEdit({
      "/endpoints": { endpoints: [{ ...row, inputs: { host: "10.0.0.5", port: "2399" }, secrets: [{ input: "login", state: "deleted" }] }] },
    });
    const login = (await screen.findByLabelText("login")) as HTMLInputElement;
    expect(login.value).toBe("");
    expect(login.parentElement!.textContent).toMatch(/deleted/);
  });

  it("leaves what someone else changed while the edit was open (#4182)", async () => {
    const bodies: unknown[] = [];
    let port = "2399";
    const slot = await mountEdit({
      "/endpoints": () => ({ endpoints: [{ ...row, inputs: { ...row.inputs, port } }] }),
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    await screen.findByLabelText("port");
    port = "8023";
    refetch();
    await new Promise((r) => setTimeout(r, 0));
    fireEvent.input(screen.getByPlaceholderText("Control processor"), { target: { value: "Mine" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ label: "Mine" });
  });

  it("an emptied probe target is sent empty, so the server refuses it by name (#4183)", async () => {
    const bodies: unknown[] = [];
    const slot = await mountEdit({
      "/endpoints": { endpoints: [{ id: row.id, name: "telnet", transport: "telnet", params: { target: "10.0.0.5:2399" } }] },
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    fireEvent.input(await screen.findByDisplayValue("10.0.0.5:2399"), { target: { value: "" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ params: { target: "" } });
  });

  it("a cleared input is sent empty, so the server clears it (or refuses a required one)", async () => {
    const bodies: unknown[] = [];
    const slot = await mountEdit({
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    fireEvent.input(await screen.findByLabelText("port"), { target: { value: "" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ inputs: { port: "" } });
  });

  it("an endpoint pinned to an outpost can go back to inheriting, which clears the pin with an empty outpost (#3514)", async () => {
    const bodies: unknown[] = [];
    const slot = await mountEdit({
      "/endpoints": { endpoints: [{ ...row, outpost: "edge-1" }] },
      "/outposts": { outposts: [{ name: "edge-1" }] },
      "/components/{name}/effective-placement": { placement: { outpost: "edge-hq", source: "location", source_id: uuidFor("hq-loc"), source_name: "hq", source_label: "Headquarters" }, candidates: [] },
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect([...select.options].map((o) => o.textContent)).toEqual(["Use what it inherits: edge-hq", "The server (pinned)", "edge-1"]));
    expect(select.value).toBe("edge-1");
    fireEvent.change(select, { target: { value: "" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ outpost: "" });
  });

  it("shows the server's refusal when clearing a pin needs secret:bind", async () => {
    const refusal = "Moving this endpoint to another collector needs secret:bind: it holds the secret lab-key.";
    const slot = await mountEdit({
      "/endpoints": { endpoints: [{ ...row, outpost: "edge-1" }] },
      "/outposts": { outposts: [{ name: "edge-1" }] },
      "PATCH /endpoints/{endpoint}": () => reply({ status: 403, title: "Forbidden", detail: refusal }, 403),
    });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect(select.value).toBe("edge-1"));
    fireEvent.change(select, { target: { value: "" } });
    await expect(slot.save()).rejects.toBeTruthy();
    expect(slot.saveError()).toContain(refusal);
  });

  it("an unpinned endpoint's no-pin choice names the collector it inherits and where that was set (#3514)", async () => {
    const inherited = { placement: { outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" }, candidates: [] };
    await mountEdit({ "/components/{name}/effective-placement": inherited, "/outposts": { outposts: [{ name: "outpost-a" }] } });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect([...select.options].map((o) => o.textContent)).toContain("outpost-a"));
    expect([...select.options].map((o) => o.textContent)).toEqual(["Use what it inherits: outpost-a", "The server (pinned)", "outpost-a"]);
    expect(select.value).toBe("");
  });

  it("an endpoint pinned to the server can go back to inheriting, and the choice says what it inherits (#3514)", async () => {
    const bodies: unknown[] = [];
    const inherited = { placement: { outpost: "outpost-a", source: "platform" }, candidates: [] };
    const slot = await mountEdit({
      "/endpoints": { endpoints: [{ ...row, pinned_to_server: true }] },
      "/components/{name}/effective-placement": inherited,
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect(select.options[0].textContent).toBe("Use what it inherits: outpost-a"));
    expect(select.value).toBe("@server");
    fireEvent.change(select, { target: { value: "" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ pinned_to_server: false });
  });

  it("a label-only edit sends no inputs", async () => {
    const bodies: unknown[] = [];
    const slot = await mountEdit({
      "PATCH /endpoints/{endpoint}": (req: Req) => {
        bodies.push(req.body);
        return row;
      },
    });
    fireEvent.input(await screen.findByLabelText("Label"), { target: { value: "Lobby panel" } });
    await slot.save();
    await waitFor(() => expect(bodies.length).toBe(1));
    expect(bodies[0]).toEqual({ label: "Lobby panel" });
  });
});

// The blade reads the endpoint's held session (#1059): the pill, the ladder,
// the reason, Retry gated on endpoint:retry, and the path to fix a refused
// credential in place, which is this blade's own edit.
describe("endpoint blade, held session", () => {
  const telnet: Driver = {
    id: uuidFor("newtron-nvp-telnet"), name: "newtron-nvp-telnet", label: "Newtron NVP over Telnet", namespace: "builtin", official: true,
    spec: { version: 1, transport: "telnet", inputs: [
      { name: "host", kind: "string", required: true },
      { name: "port", kind: "number", default: "23" },
      { name: "login", kind: "secret", secret_type: "basic-auth", required: true },
    ], polls: [] },
  };
  const compId = uuidFor("panel-2");
  const row = {
    id: uuidFor("ep-rejected"), name: "telnet", transport: "telnet", component: "panel-2", component_id: compId,
    params: { target: "127.60.0.9:23" }, driver: "newtron-nvp-telnet", driver_id: uuidFor("newtron-nvp-telnet"),
    inputs: { host: "127.60.0.9", port: "23", login: "panel-login-old" },
  };
  const now = new Date().toISOString();
  const reach: Reachability = {
    component: "panel-2",
    endpoints: [{
      id: row.id, endpoint: "telnet", transport: "telnet", outpost: "edge-hq", last_seen: now,
      reachability: { value: "up", ts: now }, responsive: { value: "up", ts: now }, authenticated: { value: "no", ts: now },
      session: { state: "rejected", ts: now, reason: "auth: auth rejected" },
      rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: now }], history: [],
    }],
  };
  const operator: Me = { user: { id: "op", kind: "person" }, permissions: ["*:read", "endpoint:update", "endpoint:retry"], fleet_permissions: ["*:read"], grants: [] };
  const viewer: Me = { user: { id: "vw", kind: "person" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [] };

  async function mountHeld(me: Me) {
    const server = serve({
      "/endpoints": { endpoints: [row] },
      "/drivers": { drivers: [telnet] },
      "/auth/me": me,
      "/components/{name}/reachability": reach,
      "/components/{name}/metrics": { metrics: [] },
      "/components/{name}/properties": { properties: [] },
      "/outposts": { outposts: [] },
      "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    });
    const slot = createEditSlot();
    const blades = { pop: () => {} } as unknown as BladeController;
    render(() => (
      <BladesContext value={blades}>
        <BladeEditContext value={slot}>
          <endpointBlade.Body id={row.id} />
        </BladeEditContext>
      </BladesContext>
    ));
    await server.settle();
    return slot;
  }

  it("reads the session rejected, with its reason and its ladder", async () => {
    await mountHeld(operator);
    expect(screen.getByTestId("session-pill").dataset.state).toBe("rejected");
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: auth rejected");
    expect(screen.getAllByTestId("ladder-rung").map((r) => r.dataset.status)).toEqual(["pass", "pass", "held"]);
    expect((screen.getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("fixes the refused credential in place: the blade's own edit, the secret input focused", async () => {
    const slot = await mountHeld(operator);
    fireEvent.click(screen.getByRole("button", { name: "Edit credential" }));
    expect(slot.editing()).toBe(true);
    const login = (await screen.findByLabelText("login")) as HTMLInputElement;
    expect(login.value).toBe("panel-login-old");
    await waitFor(() => expect(document.activeElement).toBe(login));
  });

  it("greys Retry for a viewer and offers no edit", async () => {
    await mountHeld(viewer);
    expect((screen.getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByLabelText(/needs the endpoint:retry permission/i)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Edit credential" })).toBeNull();
  });
});

// #1110: an endpoint gated by its reachability probe alone (an snmp community
// the agent refuses) holds no session, and its blade reads the refusal the
// same way: the reason, Retry, and Edit credential into the community input.
describe("endpoint blade, a probe's gate with no held session", () => {
  const snmp: Driver = {
    id: uuidFor("snmp-generic"), name: "snmp-generic", label: "Generic SNMP", namespace: "builtin", official: true,
    spec: { version: 1, transport: "snmp", inputs: [
      { name: "host", kind: "string", required: true },
      { name: "port", kind: "number", default: "161" },
      { name: "community", kind: "secret", secret_type: "snmp-community", required: true },
    ], polls: [] },
  };
  const compId = uuidFor("panel-3");
  const row = {
    id: uuidFor("ep-snmp-gated"), name: "snmp", transport: "snmp", component: "panel-3", component_id: compId,
    params: { target: "127.60.0.9:10161" }, driver: "snmp-generic", driver_id: uuidFor("snmp-generic"),
    inputs: { host: "127.60.0.9", port: "10161", community: "snmp-revoked" },
  };
  const now = new Date().toISOString();
  const reach: Reachability = {
    component: "panel-3",
    endpoints: [{
      id: row.id, endpoint: "snmp", transport: "snmp", outpost: "edge-hq", last_seen: now,
      reachability: { value: "down", ts: now }, responsive: { value: "down", ts: now }, authenticated: { value: "no", ts: now },
      rejection: { rung: "authenticated", class: "auth", ts: now, reason: "auth: the agent answered authorizationError for the community" },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: now }], history: [],
    }],
  };
  const operator: Me = { user: { id: "op", kind: "person" }, permissions: ["*:read", "endpoint:update", "endpoint:retry"], fleet_permissions: ["*:read"], grants: [] };

  it("reads the refusal and fixes the community in place", async () => {
    const server = serve({
      "/endpoints": { endpoints: [row] },
      "/drivers": { drivers: [snmp] },
      "/auth/me": operator,
      "/components/{name}/reachability": reach,
      "/components/{name}/metrics": { metrics: [] },
      "/components/{name}/properties": { properties: [] },
      "/outposts": { outposts: [] },
      "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    });
    const slot = createEditSlot();
    const blades = { pop: () => {} } as unknown as BladeController;
    render(() => (
      <BladesContext value={blades}>
        <BladeEditContext value={slot}>
          <endpointBlade.Body id={row.id} />
        </BladeEditContext>
      </BladesContext>
    ));
    await server.settle();
    expect(screen.queryByTestId("session-pill")).toBeNull();
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: the agent answered authorizationError for the community");
    expect((screen.getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Edit credential" }));
    expect(slot.editing()).toBe(true);
    const community = (await screen.findByLabelText("community")) as HTMLInputElement;
    expect(community.value).toBe("snmp-revoked");
    await waitFor(() => expect(document.activeElement).toBe(community));
  });
});

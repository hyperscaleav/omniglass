import { describe, it, expect } from "vitest";
import { renderRoutes, screen, waitFor, fireEvent, within } from "../testing/render";
import { useLocation, useParams } from "@solidjs/router";
import AddComponentFlow from "./AddComponentFlow";
import { type Product } from "../lib/products";
import { type ComponentType } from "../lib/component_types";
import { type Driver } from "../lib/drivers";
import { type System } from "../lib/systems";
import { type Location } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req, type Server } from "../testing/server";
import { toasts, clearToasts } from "../lib/toast";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";
import { pickTree } from "./TreeSelect.testkit";
import { revalidated } from "../lib/read";

// The add-a-component flow (#2460), walked as an operator walks it against a
// stubbed API: each step, the driver the product suggests, the simulated
// device that fills the address, the credential picked from a list, the test,
// and the promise that a saved component is only ever deleted by a Delete (#3881).

const C_NEW = uuidFor("c-new");
const E_NEW = uuidFor("e-new");
const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const types: ComponentType[] = [
  { id: uuidFor("ct-device"), name: "device", label: "Device", namespace: "builtin", official: true, forked: false, stem: "device" },
  { id: uuidFor("ct-display"), name: "display", label: "Display", namespace: "builtin", official: true, forked: false, parent: "device", stem: "display" },
] as ComponentType[];
const products: Product[] = [
  { id: uuidFor("p-55"), name: "boreal-edge-55", label: "Boreal Edge 55", kind: "device", component_type: "display", component_type_id: uuidFor("ct-display"), vendor: "boreal", driver: "boreal-edge-snmp", namespace: "builtin", official: true },
  { id: uuidFor("p-65"), name: "boreal-edge-65", label: "Boreal Edge 65", kind: "device", component_type: "display", component_type_id: uuidFor("ct-display"), vendor: "boreal", driver: "boreal-edge-http", namespace: "builtin", official: true },
  { id: uuidFor("p-booking"), name: "booking-service", label: "Booking Service", kind: "service", component_type: "cloud-service", component_type_id: uuidFor("ct-cloud"), driver: "booking-push", namespace: "local", official: false },
];
const poll = { name: "identity", schedule: { every: "30s" }, request: {}, emits: [] };
const drivers: Driver[] = [
  { id: uuidFor("d1"), name: "aa-other", label: "AA Other", namespace: "builtin", official: true, spec: { version: 1, transport: "http", polls: [poll] } },
  { id: uuidFor("d2"), name: "boreal-edge-http", label: "Boreal Edge HTTP", namespace: "builtin", official: true, spec: { version: 1, transport: "http", polls: [poll] } },
  {
    id: uuidFor("d3"),
    name: "boreal-edge-snmp",
    label: "Boreal Edge SNMP",
    namespace: "builtin", official: true,
    spec: {
      version: 1,
      transport: "snmp",
      inputs: [
        { name: "host", kind: "string", required: true },
        { name: "port", kind: "number", default: "161" },
        { name: "community", kind: "secret", secret_type: "snmp-community", required: true },
      ],
      polls: [poll],
    },
  },
];
drivers.push({ id: uuidFor("d4"), name: "booking-push", label: "Booking Push", namespace: "local", official: false, spec: { version: 1 } });
const room: Location = { id: uuidFor("l-room"), name: "lobby", label: "Lobby", location_type: "room", effective_tags: {} };
const systems: System[] = [{ id: uuidFor("s-lobby"), name: "lobby-av", label: "Lobby AV", location_id: room.id, member_count: 0, actions: ["update"] } as System];
const secrets = [
  { id: uuidFor("s-near"), name: "sim-community", label: "Lobby community", secret_type: "snmp-community", owner_kind: "location", owner_name: "lobby", fields: [] },
  { id: uuidFor("s1"), name: "sim-community", label: "Sim community", secret_type: "snmp-community", owner_kind: "platform", fields: [] },
  { id: uuidFor("s2"), name: "kestrel-login", secret_type: "http-basic", owner_kind: "platform", fields: [] },
];
const fleet = { connected: true, outposts: [{ outpost: "edge-hq", connected: true, last_seen: "", capabilities: {}, impairments: { available: true }, components: [{ component_id: "x", component: "display-1", product: "boreal-edge-55", address: "127.60.0.4", hits: 1, hits_by_protocol: {}, impaired: false, serving: true, status: "running" }] }] };
const plan = { outpost: "edge-hq", product: "boreal-edge-55", address: "127.60.0.9", endpoints: [{ driver: "boreal-edge-snmp", inputs: { host: "127.60.0.9", port: "161", community: "sim-community" } }] };
const slots = [
  { name: "display", label: "Display", accepted_types: ["display"], pinned_products: null, assigned: 0, assigned_to: [], from_standard: true, quorum: 1 },
  { name: "codec", label: "Codec", accepted_types: ["codec"], pinned_products: null, assigned: 0, assigned_to: [], from_standard: true, quorum: 1 },
];

type Calls = string[] & { server: Server };
let fake!: Server;

// What the API answers the flow: the catalogs its pickers read, the system's slots,
// the simulator's plan, and the writes it makes. `calls` lists the writes, each as
// its method, path and body, in the order the flow made them.
function stub(opts: { pollFails?: { status: number; detail: string }; endpointRefusedOnce?: boolean; endpointLost?: boolean; addressTaken?: boolean; hiddenOccupants?: boolean; presentation?: string; bindings?: unknown[]; as?: Me } = {}) {
  const log: string[] = [];
  let endpoints: unknown[] = [];
  let created = false;
  // The simulator takes the new device on at its next pull: the first read
  // after the create does not list it, the next one serves it.
  let simReads = 0;
  let plans = 0;
  let endpointRefused = false;
  const wrote = (req: Req) => log.push(`${req.method} ${req.path}` + (req.method === "POST" || req.method === "PUT" || req.method === "PATCH" ? ` ${req.body === undefined ? "" : JSON.stringify(req.body)}` : ""));
  const renderLabel = (req: Req) => {
    const b = req.body as { name?: string };
    return b.name ? { name: b.name, label: "", rule: "" } : { name: "display-3", ordinal: 3, label: "Display 3", rule: "" };
  };
  const server = serve({
    "/auth/me": opts.as ?? me,
    "/auth/status": { bootstrapped: true, lab: true, presentation: opts.presentation ?? "lab", sso_providers: [] },
    "/products": { products },
    "/component-types": { component_types: types },
    "/drivers": { drivers },
    "/systems": { systems },
    "/locations": { locations: [room] },
    "/location-types": { location_types: [] },
    "/outposts": { outposts: [{ name: "edge-hq", enrolled: true }] },
    // The platform names edge-hq, so what a device takes with no pin is the outpost (#3514).
    "/outpost-bindings": { bindings: (opts.bindings ?? [{ id: uuidFor("b-platform"), owner_kind: "platform", outpost: "edge-hq" }]).filter((b) => (b as { owner_kind: string }).owner_kind === "platform") },
    // The server says what the chosen location gives: its own binding, else the platform's, else the server.
    "/locations/{name}/effective-placement": () => {
      const bs = (opts.bindings ?? [{ id: uuidFor("b-platform"), owner_kind: "platform", outpost: "edge-hq" }]) as { owner_kind: string; outpost?: string }[];
      const loc = bs.find((b) => b.owner_kind === "location");
      const plat = bs.find((b) => b.owner_kind === "platform");
      if (loc) return { placement: { outpost: loc.outpost, source: "location", source_id: room.id, source_name: room.name, source_label: room.label }, candidates: [] };
      if (plat) return { placement: { outpost: plat.outpost, source: "platform" }, candidates: [] };
      return { placement: { source: "default" }, candidates: [] };
    },
    "/secrets": { secrets },
    "/metric-types": { metric_types: [] },
    "POST /components:renderLabel": renderLabel,
    "POST /systems:renderLabel": renderLabel,
    "POST /locations:renderLabel": renderLabel,
    "/systems/{name}/slots": { slots: opts.hiddenOccupants ? slots.map((r) => (r.name === "display" ? { ...r, assigned: 3, assigned_to: ["display-1"] } : r)) : slots },
    "/outposts/{outpost}/simulation/components:plan": () => {
      plans++;
      // Another add took the first address between the step and the commit.
      if (opts.addressTaken && plans > 1) return { ...plan, address: "127.60.0.10", endpoints: [{ ...plan.endpoints[0], inputs: { ...plan.endpoints[0].inputs, host: "127.60.0.10" } }] };
      return plan;
    },
    "/endpoints": () => ({ endpoints }),
    "/simulation": () => {
      if (!created) return fleet;
      simReads++;
      const mine = { ...fleet.outposts[0].components[0], component_id: C_NEW, component: "display-3", address: "127.60.0.9", serving: simReads > 1 };
      return { ...fleet, outposts: [{ ...fleet.outposts[0], components: [...fleet.outposts[0].components, mine] }] };
    },
    "POST /components": (req: Req) => {
      wrote(req);
      created = true;
      return reply({ id: C_NEW, name: "display-3" }, 201);
    },
    "PUT /systems/{name}/slots/{slot}/assignments/{component}": (req: Req) => {
      wrote(req);
      return reply(null, 204);
    },
    "POST /endpoints": (req: Req) => {
      wrote(req);
      if (opts.endpointLost) return Promise.reject(new TypeError("Failed to fetch"));
      if (opts.endpointRefusedOnce && !endpointRefused) {
        endpointRefused = true;
        return reply({ title: "Unprocessable Entity", status: 422, detail: "input host: not a valid address" }, 422);
      }
      endpoints = [{ id: E_NEW, name: "snmp", transport: "snmp", driver: "boreal-edge-snmp", outpost: "edge-hq", component_id: C_NEW }];
      return reply(endpoints[0], 201);
    },
    "POST /endpoints/{endpoint}/polls/{poll}:run": (req: Req) => {
      wrote(req);
      if (opts.pollFails) return reply({ title: "x", ...opts.pollFails }, opts.pollFails.status);
      return { endpoint: "snmp", outpost: "edge-hq", poll: "identity", samples: [{ name: "model-number", text: "Edge 55", ts: "2026-11-23T14:00:00Z" }], took_ms: 4 };
    },
    "PATCH /endpoints/{endpoint}": (req: Req) => {
      wrote(req);
      return reply(endpoints[0], 200);
    },
    "DELETE /endpoints/{endpoint}": (req: Req) => {
      wrote(req);
      endpoints = [];
      return reply(null, 204);
    },
    "DELETE /components/{name}": (req: Req) => {
      wrote(req);
      endpoints = [];
      return reply(null, 204);
    },
  });
  fake = server;
  return Object.assign(log, { server }) as Calls;
}

async function mount(path = "/components/add") {
  window.history.pushState({}, "", path);
  renderRoutes([
    { path: "/components/add", component: AddComponentFlow },
    { path: "/components/:id", component: () => <div data-testid="landed" data-search={useLocation().search}>{useParams().id}</div> },
    { path: "/explore", component: () => <div data-testid="explore" /> },
  ]);
  await fake.settle();
}

// The rail's primary button, pressed once it is enabled (the name draft, the
// slots and the plan answer on their own schedule).
async function next(name = "Next") {
  const b = await screen.findByRole("button", { name });
  await waitFor(() => expect((b as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(b);
}
const current = () => document.querySelector("[aria-current=step]")?.textContent;

// The happy path up to the commit, shared by every test that needs a created pair.
async function walkToCredentials() {
  await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
  await next();
  await waitFor(() => expect(current()).toBe("Where"));
  await pickTree(screen.getByLabelText("System"), "Lobby AV");
  await waitFor(() => expect(screen.getByText(/Taken from Lobby AV/)).toBeTruthy());
  const slot = (await screen.findByLabelText("Slot")) as HTMLSelectElement;
  await waitFor(() => expect([...slot.options].map((o) => o.textContent)).toEqual(["No slot", "Display"]));
  fireEvent.change(slot, { target: { value: "display" } });
  await next();
  await waitFor(() => expect(current()).toBe("Endpoint"));
  fireEvent.click(await screen.findByRole("button", { name: "Use a simulated component" }));
  await waitFor(() => expect((screen.getByLabelText(/host/) as HTMLInputElement).value).toBe("127.60.0.9"));
  await next();
  await waitFor(() => expect(current()).toBe("Credentials"));
  await fake.settle();
}

describe("AddComponentFlow", () => {
  // A showcase hides the lab's simulator (#3225): the Endpoint step offers no
  // "Use a simulated component", so the flow reads as a real install's. A lab does.
  it.each([
    ["showcase", false],
    ["lab", true],
  ])("in %s, the Endpoint step's simulated device block shown is %s", async (presentation, shown) => {
    stub({ presentation });
    await mount("/components/add");
    await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await pickTree(screen.getByLabelText("System"), "Lobby AV");
    await waitFor(() => expect(screen.getByText(/Taken from Lobby AV/)).toBeTruthy());
    const slot = (await screen.findByLabelText("Slot")) as HTMLSelectElement;
    await waitFor(() => expect([...slot.options].map((o) => o.textContent)).toEqual(["No slot", "Display"]));
    fireEvent.change(slot, { target: { value: "display" } });
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    await screen.findByLabelText(/host/);
    if (shown) expect(await screen.findByTestId("simulated-device")).toBeTruthy();
    else {
      await new Promise((r) => setTimeout(r, 50));
      expect(screen.queryByTestId("simulated-device")).toBeNull();
      expect(screen.queryByRole("button", { name: "Use a simulated component" })).toBeNull();
    }
  });

  // The outposts list takes a fleet-wide grant (#4376).
  it("asks for no outpost list when the person has no fleet-wide outpost read", async () => {
    const calls = stub({ as: { ...me, permissions: ["*:read", "component:create", "endpoint:create"], fleet_permissions: [] } });
    await mount("/components/add");
    expect(calls.server.callsTo("GET", "/outposts")).toEqual([]);
  });

  it("offers products by name, type and vendor", async () => {
    stub();
    await mount();
    const offered = await typeInPicker(screen.getByLabelText("Product"), "display");
    expect(offered).toEqual(["Boreal Edge 55Display, boreal", "Boreal Edge 65Display, boreal"]);
  });

  it("walks product, location, simulated endpoint and picked credential to a test that read values, then lands on the component", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    // The credential is a picker, preset from the simulator's plan, never a typed name.
    expect((screen.getByLabelText("community") as HTMLInputElement).value).toBe("Sim community");
    expect([...calls]).toEqual([]);
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    expect(calls[0]).toMatch(/^POST \/components .*"product":"boreal-edge-55".*/);
    expect(JSON.parse(calls[0].slice("POST /components ".length))).toMatchObject({ product: "boreal-edge-55", expected_name: "display-3", system: systems[0].id, location: room.id });
    expect(calls[1]).toBe(`PUT /systems/${systems[0].id}/slots/display/assignments/${C_NEW} `);
    expect(JSON.parse(calls[2].slice("POST /endpoints ".length))).toEqual({ driver: "boreal-edge-snmp", inputs: { host: "127.60.0.9", port: "161", community: secrets[1].id }, component: C_NEW });
    // A new simulated device: the test waits for the simulator to serve it,
    // then runs on its own and shows what it read.
    expect((await screen.findByTestId("sim-wait")).textContent).toMatch(/127\.60\.0\.9/);
    await screen.findByText("Edge 55", {}, { timeout: 5000 });
    expect(screen.queryByTestId("sim-wait")).toBeNull();
    await next("Open the component");
    await waitFor(() => expect(screen.getByTestId("landed").textContent).toBe(C_NEW));
    // #3093: it lands on Telemetry, where the values the test read are listed.
    expect(screen.getByTestId("landed").dataset.search).toBe("?tab=telemetry");
    expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
  });

  // #3514: the endpoint takes what its location gives unless the operator pins it.
  async function toEndpoint(opts: { lab?: boolean; system?: boolean } = {}) {
    await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    if (opts.system) {
      await pickTree(screen.getByLabelText("System"), "Lobby AV");
      await waitFor(() => expect(screen.getByText(/Taken from Lobby AV/)).toBeTruthy());
    }
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
  }
  const lobbyBinding = { id: uuidFor("b-lobby"), owner_kind: "location", owner_id: room.id, owner_name: "lobby", outpost: "edge-hq" };

  it("defaults to no pin and names what the chosen location gives (#3514)", async () => {
    stub({ bindings: [lobbyBinding] });
    await mount();
    await toEndpoint({ system: true });
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect(select.options[0].textContent).toBe("Use what it inherits: edge-hq"));
    expect(select.value).toBe("");
    expect([...select.options].map((o) => o.textContent)).toEqual(["Use what it inherits: edge-hq", "The server (pinned)", "edge-hq"]);
    // It is ready to go on with no pin chosen.
    fireEvent.input(await screen.findByLabelText(/host/), { target: { value: "10.0.0.5" } });
    await waitFor(() => expect((screen.getByRole("button", { name: "Next" }) as HTMLButtonElement).disabled).toBe(false));
  });

  it("with nothing bound, the default is the server and no pin is sent (#3514)", async () => {
    const calls = stub({ bindings: [] });
    await mount();
    await toEndpoint();
    const select = (await screen.findByLabelText("Collected by")) as HTMLSelectElement;
    await waitFor(() => expect(select.options[0].textContent).toBe("Use what it inherits: the server"));
    fireEvent.input(await screen.findByLabelText(/host/), { target: { value: "10.0.0.5" } });
    await next();
    await pickInPicker(screen.getByLabelText("community"), "Sim community");
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    const body = JSON.parse(calls.find((c) => c.startsWith("POST /endpoints"))!.slice("POST /endpoints ".length));
    expect(body.outpost).toBeUndefined();
    expect(body.pinned_to_server).toBeUndefined();
  });

  it("still pins to a chosen outpost (#3514)", async () => {
    const calls = stub({ bindings: [] });
    await mount();
    await toEndpoint();
    fireEvent.input(await screen.findByLabelText(/host/), { target: { value: "10.0.0.5" } });
    fireEvent.change(screen.getByLabelText("Collected by"), { target: { value: "edge-hq" } });
    await next();
    await pickInPicker(screen.getByLabelText("community"), "Sim community");
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    const body = JSON.parse(calls.find((c) => c.startsWith("POST /endpoints"))!.slice("POST /endpoints ".length));
    expect(body.outpost).toBe("edge-hq");
  });

  it("in a lab with no binding the server is the default, so no simulated device is offered (#3514)", async () => {
    stub({ presentation: "lab", bindings: [] });
    await mount();
    await toEndpoint();
    await screen.findByLabelText(/host/);
    expect(screen.queryByTestId("simulated-device")).toBeNull();
    expect(screen.getByText(/cannot reach this lab's simulated components/)).toBeTruthy();
  });

  it("in a lab where the location gives the simulator's outpost, the simulated device is offered and needs no pin (#3514)", async () => {
    stub({ presentation: "lab", bindings: [lobbyBinding] });
    await mount();
    await toEndpoint({ system: true });
    expect(await screen.findByTestId("simulated-device")).toBeTruthy();
  });

  it("preselects the product's own driver and lists its kin before the rest", async () => {
    stub();
    await mount("/components/add?product=boreal-edge-55");
    await next();
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    const driver = screen.getByLabelText("Driver") as HTMLInputElement;
    await waitFor(() => expect(driver.value).toBe("Boreal Edge SNMP"));
    const offered = await typeInPicker(driver, "");
    expect(offered).toEqual(["Boreal Edge SNMPthis product's driver", "Boreal Edge HTTPused by other Display products"]);
  });

  // A product whose driver only receives pushes takes no endpoint (#3633).
  it("finishes a product that sends its own data without an endpoint", async () => {
    const calls = stub();
    await mount("/components/add?product=booking-service");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    expect(screen.getByTestId("sends-its-own-data").textContent).toMatch(/needs no endpoint/);
    expect(screen.queryByLabelText("Driver")).toBeNull();
    expect(screen.queryByLabelText("Collected by")).toBeNull();
    expect([...document.querySelectorAll("ol[aria-label=Steps] li")].map((s) => s.textContent)).toEqual(["Product", "Where", "Endpoint", "Done"]);
    await next("Create the component");
    await waitFor(() => expect(screen.getByTestId("landed").textContent).toBe(C_NEW));
    expect(calls).toHaveLength(1);
    expect(calls[0]).toMatch(/^POST \/components .*"product":"booking-service"/);
  });

  it("a create that lands after the person left says so and moves nobody (#4180)", async () => {
    clearToasts();
    const calls = stub();
    let answer!: () => void;
    const held = new Promise<void>((r) => (answer = r));
    fake.set("POST /components", async () => {
      await held;
      return reply({ id: C_NEW, name: "display-3" }, 201);
    });
    await mount("/components/add?product=booking-service");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    await next("Create the component");
    window.history.pushState({}, "", "/explore");
    window.dispatchEvent(new PopStateEvent("popstate"));
    await screen.findByTestId("explore");
    answer();
    await waitFor(() => expect(toasts().map((t) => t.title)).toEqual(["Component created."]));
    await fake.settle();
    expect(window.location.pathname).toBe("/explore");
    toasts()[0].action!.onClick();
    await waitFor(() => expect(screen.getByTestId("landed").textContent).toBe(C_NEW));
    expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
    clearToasts();
  });

  it("a create refused after the person left is still reported (#4180)", async () => {
    clearToasts();
    stub();
    let answer!: () => void;
    const held = new Promise<void>((r) => (answer = r));
    fake.set("POST /components", async () => {
      await held;
      return reply({ title: "Conflict", status: 409, detail: "name taken" }, 409);
    });
    await mount("/components/add?product=booking-service");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    await next("Create the component");
    window.history.pushState({}, "", "/explore");
    window.dispatchEvent(new PopStateEvent("popstate"));
    await screen.findByTestId("explore");
    answer();
    await waitFor(() => expect(toasts().map((t) => t.title)).toEqual(["The component was not saved."]));
    await fake.settle();
    expect(window.location.pathname).toBe("/explore");
    clearToasts();
  });

  it("offers that product's driver to no other product", async () => {
    stub();
    await mount("/components/add?product=boreal-edge-55");
    await next();
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    fireEvent.click(screen.getByLabelText("Show every driver"));
    const offered = await typeInPicker(screen.getByLabelText("Driver"), "");
    expect(offered.join()).toContain("AA Other");
    expect(offered.join()).not.toContain("Booking Push");
  });

  // #3881: saving makes a real component. It is created with no hidden
  // "being added" mark, so it shows in every list at once, and nothing deletes
  // it without a person pressing Delete.
  it("creates the component with no mark, and leaving by the Explore link keeps it with no prompt", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    expect(JSON.parse(calls[0].slice("POST /components ".length))).not.toHaveProperty("being_added");
    await screen.findByText("Edge 55", {}, { timeout: 5000 });
    fireEvent.click(screen.getByRole("button", { name: /Explore/ }));
    await screen.findByTestId("explore");
    await fake.settle();
    expect(calls.filter((c) => c.startsWith("DELETE") || c.includes(":finishAdding"))).toEqual([]);
  });

  it("asks on a Cancel after the save, and Keep it keeps the component", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await screen.findByText("Edge 55", {}, { timeout: 5000 });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toMatch(/Delete display-3\?/);
    fireEvent.click(within(dialog).getByRole("button", { name: "Keep it" }));
    await screen.findByTestId("explore");
    await fake.settle();
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
  });

  it("asks on a Cancel after the save, and Delete removes the endpoint, then the component", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await screen.findByText("Edge 55", {}, { timeout: 5000 });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await screen.findByTestId("explore");
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([`DELETE /endpoints/${E_NEW}`, `DELETE /components/${C_NEW}`]);
  });

  it("goes Back from the test without deleting, and saving again updates the endpoint in place", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await screen.findByText("Edge 55", {}, { timeout: 5000 });
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await waitFor(() => expect(current()).toBe("Credentials"));
    await next("Save and test");
    await waitFor(() => expect(current()).toBe("Test"));
    const patch = calls.find((c) => c.startsWith(`PATCH /endpoints/${E_NEW} `));
    expect(patch).toBeTruthy();
    expect(JSON.parse(patch!.slice(`PATCH /endpoints/${E_NEW} `.length)).inputs).toEqual({ host: "127.60.0.9", port: "161", community: secrets[1].id });
    expect(calls.filter((c) => c.startsWith("POST /components ") || c.startsWith("POST /endpoints "))).toHaveLength(2);
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
  });

  // #3881: nothing a person creates deletes itself, a failed save included.
  it("keeps the component when the first save's endpoint is refused, and the next save creates the endpoint", async () => {
    const calls = stub({ endpointRefusedOnce: true });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Endpoint"));
    expect(screen.getByRole("alert").textContent).toMatch(/not a valid address/);
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
    await next();
    await waitFor(() => expect(current()).toBe("Credentials"));
    await next("Save and test");
    await waitFor(() => expect(current()).toBe("Test"));
    expect(calls.filter((c) => c.startsWith("POST /components "))).toHaveLength(1);
    expect(calls.filter((c) => c.startsWith("POST /endpoints "))).toHaveLength(2);
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
  });

  // #4185: a lost answer is not a refusal, and the flow must not call it one.
  it("does not call an endpoint with no answer refused", async () => {
    stub({ endpointLost: true });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Endpoint"));
    expect(screen.getByRole("alert").textContent).toBe(
      "Saved the component. Its endpoint: The server could not be reached. This may or may not have been saved. Check before you try again.",
    );
  });

  it("does not say part was not saved when the person left and the endpoint got no answer (#4212)", async () => {
    clearToasts();
    stub();
    let answer!: () => void;
    const held = new Promise<void>((r) => (answer = r));
    fake.set("POST /endpoints", async () => {
      await held;
      return Promise.reject(new TypeError("Failed to fetch"));
    });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await waitFor(() => expect(fake.callsTo("POST", "/endpoints")).toHaveLength(1));
    window.history.pushState({}, "", "/explore");
    window.dispatchEvent(new PopStateEvent("popstate"));
    await screen.findByTestId("explore");
    answer();
    await waitFor(() => expect(toasts().map((t) => t.title)).toEqual(["Component created. Check its endpoint."]));
    await fake.settle();
    clearToasts();
  });

  it("creates nothing when cancelled before the commit", async () => {
    const calls = stub();
    await mount();
    await walkToCredentials();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await screen.findByTestId("explore");
    expect([...calls]).toEqual([]);
  });

  it("sends the server pick as a pin to the server, not as an outpost named @server (#3513)", async () => {
    const calls = stub();
    await mount();
    await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    const host = (await screen.findByLabelText(/host/)) as HTMLInputElement;
    fireEvent.input(host, { target: { value: "10.0.0.5" } });
    fireEvent.change(screen.getByLabelText("Collected by"), { target: { value: "@server" } });
    await next();
    await waitFor(() => expect(current()).toBe("Credentials"));
    await pickInPicker(screen.getByLabelText("community"), "Sim community");
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    const body = JSON.parse(calls.find((c) => c.startsWith("POST /endpoints"))!.slice("POST /endpoints ".length));
    expect(body.outpost).toBeUndefined();
    expect(body.pinned_to_server).toBe(true);
    expect(screen.getByText(/collected by/).textContent).toMatch(/the server/);
  });

  it("with the server chosen, says it cannot reach simulated devices and offers none (#3513)", async () => {
    stub({ presentation: "lab" });
    await mount("/components/add");
    await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await pickTree(screen.getByLabelText("System"), "Lobby AV");
    await waitFor(() => expect(screen.getByText(/Taken from Lobby AV/)).toBeTruthy());
    const slot = (await screen.findByLabelText("Slot")) as HTMLSelectElement;
    await waitFor(() => expect([...slot.options].map((o) => o.textContent)).toEqual(["No slot", "Display"]));
    fireEvent.change(slot, { target: { value: "display" } });
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
    expect(await screen.findByTestId("simulated-device")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Collected by"), { target: { value: "@server" } });
    await waitFor(() => expect(screen.queryByTestId("simulated-device")).toBeNull());
    expect(screen.getByText(/cannot reach this lab's simulated components/)).toBeTruthy();
    expect((screen.getByLabelText(/host/) as HTMLInputElement).value).toBe("");
  });

  async function toEndpointInLab() {
    stub({ presentation: "lab" });
    await mount("/components/add");
    await pickInPicker(screen.getByLabelText("Product"), "Boreal Edge 55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await next();
    await waitFor(() => expect(current()).toBe("Endpoint"));
  }

  it("switching to the server after taking the simulated device clears its host and offers none (#3513)", async () => {
    await toEndpointInLab();
    fireEvent.click(await screen.findByRole("button", { name: "Use a simulated component" }));
    await waitFor(() => expect((screen.getByLabelText(/host/) as HTMLInputElement).value).toBe("127.60.0.9"));
    fireEvent.change(screen.getByLabelText("Collected by"), { target: { value: "@server" } });
    await waitFor(() => expect((screen.getByLabelText(/host/) as HTMLInputElement).value).toBe(""));
    expect(screen.queryByTestId("simulated-device")).toBeNull();
  });

  it("switching to the server keeps a host the operator typed (#3513)", async () => {
    await toEndpointInLab();
    await screen.findByTestId("simulated-device");
    fireEvent.input(screen.getByLabelText(/host/), { target: { value: "10.0.0.5" } });
    fireEvent.change(screen.getByLabelText("Collected by"), { target: { value: "@server" } });
    await waitFor(() => expect(screen.queryByTestId("simulated-device")).toBeNull());
    expect((screen.getByLabelText(/host/) as HTMLInputElement).value).toBe("10.0.0.5");
  });

  it("names a refused login and goes back to the credentials, keeping the pair, and saving again updates the endpoint", async () => {
    const calls = stub({ pollFails: { status: 409, detail: "the endpoint is gated, so the poll was not sent: auth: the agent answered authorizationError for the community" } });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    const fix = await screen.findByTestId("flow-fix", {}, { timeout: 5000 });
    expect(fix.textContent).toMatch(/refused the credential/);
    fireEvent.click(within(fix).getByRole("button", { name: "Fix the credentials" }));
    await waitFor(() => expect(current()).toBe("Credentials"));
    await next("Save and test");
    await waitFor(() => expect(current()).toBe("Test"));
    expect(calls.some((c) => c.startsWith(`PATCH /endpoints/${E_NEW} `))).toBe(true);
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
  });

  it("starts in the system it was opened from, by name, with the system's location", async () => {
    stub();
    await mount("/components/add?system=lobby-av&product=boreal-edge-55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    expect(screen.getByLabelText("System").textContent).toBe("Lobby AV");
    expect(screen.getByText(/Taken from Lobby AV/)).toBeTruthy();
  });

  // The slot's own count, not the names this reader may open (#3033): three
  // occupants, one of them named, reads "3 in it".
  it("counts a slot's occupants from its assigned count, not the names the reader may read", async () => {
    stub({ hiddenOccupants: true });
    await mount("/components/add?system=lobby-av&product=boreal-edge-55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    const slot = (await screen.findByLabelText("Slot")) as HTMLSelectElement;
    await waitFor(() => expect([...slot.options].map((o) => o.textContent)).toEqual(["No slot", "Display (3 in it)"]));
  });

  it("plans the simulated device again at the commit, so an address taken since is not reused", async () => {
    const calls = stub({ addressTaken: true });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    await waitFor(() => expect(current()).toBe("Test"));
    const ep = JSON.parse(calls.find((c) => c.startsWith("POST /endpoints "))!.slice("POST /endpoints ".length));
    expect(ep.inputs.host).toBe("127.60.0.10");
  });

  it("holds every step for a caller who may not create the endpoint", async () => {
    const calls = stub();
    await mount("/components/add?product=boreal-edge-55");
    calls.server.set("/auth/me", { ...me, permissions: ["component:create", "component:read"] });
    await revalidated();
    await calls.server.settle();
    expect(await screen.findByText(/needs/)).toBeTruthy();
    const b = await screen.findByRole("button", { name: "Next" });
    await waitFor(() => expect((b as HTMLButtonElement).disabled).toBe(true));
  });

  it("sends an address that did not answer back to the endpoint step, keeping the pair", async () => {
    const calls = stub({ pollFails: { status: 504, detail: "no answer from 127.60.0.9:161" } });
    await mount();
    await walkToCredentials();
    await next("Create and test");
    const fix = await screen.findByTestId("flow-fix", {}, { timeout: 5000 });
    fireEvent.click(within(fix).getByRole("button", { name: "Fix the endpoint" }));
    await waitFor(() => expect(current()).toBe("Endpoint"));
    // Saved: the driver is the endpoint's for good, and Back stops here.
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    expect(calls.filter((c) => c.startsWith("DELETE"))).toEqual([]);
  });
});

// #4490: the flow's choice lists, each through a failed and a refused read.
describe.each([
  [502, "Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
  [403, "You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
] as const)("a list the flow could not read (%i)", (_status, start, lost) => {
  const said = (what: string) => screen.queryAllByRole("alert").some((a) => a.textContent?.startsWith(`${start} ${what}`));
  const toWhere = async () => {
    await mount("/components/add?product=boreal-edge-55");
    await next();
    await waitFor(() => expect(current()).toBe("Where"));
    await fake.settle();
  };

  it("names the products", async () => {
    stub().server.set("/products", lost);
    await mount();
    expect(said("products")).toBe(true);
  });

  it("names the systems, and does not say none is in scope", async () => {
    stub().server.set("/systems", lost);
    await toWhere();
    expect(said("systems")).toBe(true);
    expect(document.body.textContent).not.toContain("on a system you can see");
  });

  it("names the slots, and does not say none takes the product", async () => {
    stub().server.set("/systems/{name}/slots", lost);
    await toWhere();
    await pickTree(screen.getByLabelText("System"), "Lobby AV");
    await fake.settle();
    expect(said("slots")).toBe(true);
    expect(document.body.textContent).not.toContain("No slot of this system takes this product");
  });
});

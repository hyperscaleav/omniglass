import { describe, it, expect, vi } from "vitest";
import {
  STEPS,
  addComponentHref,
  commitFlow,
  commitReplanning,
  isSimAddressTaken,
  driverChoices,
  emptyDraft,
  failureStep,
  inheritedLocation,
  productOption,
  secretOptions,
  simChoice,
  withoutSimulated,
  simOutpostFor,
  slotsFor,
  splitInputs,
  stepReady,
  stepsFor,
  sendsItsOwnData,
  collectorOf,
  undoCreated,
  testsBeforeSaving,
  testBody,
  filledInputs,
  finishAdding,
  type FlowDraft,
  type FlowIO,
} from "./add_component_flow";
import { SERVER_PIN } from "./outposts";
import type { Driver } from "./drivers";
import type { Product } from "./products";
import type { ComponentType } from "./component_types";
import { uuidFor } from "./testids";

// The add-a-component flow (#2460): what each step needs, which driver the
// product suggests, which secrets fit, where a failed test sends the operator,
// and the create/undo sequence that leaves nothing behind on a cancel.

const types: ComponentType[] = [
  { id: uuidFor("t1"), name: "device", label: "Device", official: true, forked: false },
  { id: uuidFor("t2"), name: "display", label: "Display", official: true, forked: false, parent: "device", parent_id: uuidFor("t1") },
  { id: uuidFor("t3"), name: "amplifier", label: "Amplifier", official: true, forked: false, parent: "device", parent_id: uuidFor("t1") },
] as ComponentType[];

const product = (name: string, component_type: string, driver?: string, vendor?: string): Product =>
  ({ id: `p-${name}`, name, label: name.toUpperCase(), kind: "device", component_type, component_type_id: "x", driver, vendor, official: true }) as Product;

const driver = (name: string, inputs: Driver["spec"] extends infer S ? (S extends { inputs?: infer I } ? I : never) : never = [], spec = true): Driver =>
  ({ id: `d-${name}`, name, label: name, official: true, spec: spec ? { version: 1, transport: "snmp", inputs, polls: [{ name: "identity", schedule: { every: "30s" }, request: {}, emits: [] }] } : undefined }) as Driver;

const snmpInputs = [
  { name: "host", kind: "string" as const, required: true },
  { name: "port", kind: "number" as const, default: "161" },
  { name: "community", kind: "secret" as const, secret_type: "snmp-community", required: true },
];

describe("addComponentHref", () => {
  it("starts the flow where the operator stands", () => {
    expect(addComponentHref({})).toBe("/components/add");
    expect(addComponentHref({ system: "s 1", simulated: true })).toBe("/components/add?system=s+1&simulated=1");
    expect(addComponentHref({ under: "loc", product: "edge-55" })).toBe("/components/add?under=loc&product=edge-55");
  });
});

describe("STEPS", () => {
  it("walks product, where, endpoint, credentials, test, done in that order", () => {
    expect(STEPS.map((s) => s.key)).toEqual(["product", "where", "endpoint", "credentials", "test", "done"]);
  });
});

describe("productOption", () => {
  it("labels a product and tells it apart by its type and vendor", () => {
    const byName = new Map(types.map((t) => [t.name, t]));
    expect(productOption(product("edge-55", "display", undefined, "boreal"), byName)).toEqual({ value: "edge-55", label: "EDGE-55", detail: "Display, boreal" });
    expect(productOption(product("thing", "unknown"), byName).detail).toBe("unknown");
  });
});

describe("driverChoices", () => {
  const products = [product("edge-55", "display", "edge-snmp"), product("edge-65", "display", "edge-http"), product("amp", "amplifier", "amp-snmp")];
  const drivers = [driver("amp-snmp"), driver("edge-http"), driver("edge-snmp"), driver("stub", [], false), driver("generic")];

  it("puts the product's own driver first, then the drivers its kin use, and never a stub", () => {
    const got = driverChoices(drivers, products, "edge-55", false);
    expect(got.map((c) => [c.driver.name, c.why])).toEqual([
      ["edge-snmp", "product"],
      ["edge-http", "kin"],
    ]);
  });

  it("adds every other attachable driver when asked for all", () => {
    const got = driverChoices(drivers, products, "edge-55", true);
    expect(got.map((c) => c.driver.name)).toEqual(["edge-snmp", "edge-http", "amp-snmp", "generic"]);
    expect(got.find((c) => c.driver.name === "stub")).toBeUndefined();
  });

  it("offers everything attachable when the product names no driver and has no kin", () => {
    expect(driverChoices(drivers, [product("lone", "display")], "lone", false).map((c) => c.why)).toEqual(["other", "other", "other", "other"]);
  });
});

// A driver with no transport only receives what its service pushes (#3633): the
// server refuses it an endpoint, so the flow must not offer it one.
describe("a product that sends its own data", () => {
  const pushOnly = { ...driver("booking-push"), spec: { version: 1 } } as Driver;
  const drivers = [driver("edge-snmp"), pushOnly, driver("stub", [], false)];
  const products = [product("booking", "service", "booking-push"), product("other-service", "service", "edge-snmp"), product("edge-55", "display", "edge-snmp"), product("plain", "service")];

  it("is one whose driver names no transport, and not one whose driver is a stub or is missing", () => {
    expect(products.map((p) => sendsItsOwnData(drivers, p))).toEqual([true, false, false, false]);
    expect(sendsItsOwnData(drivers, product("s", "service", "stub"))).toBe(false);
    expect(sendsItsOwnData(drivers, undefined)).toBe(false);
  });

  it("is never offered an endpoint's driver, and its own is offered to nobody else", () => {
    expect(driverChoices(drivers, products, "booking", false)).toEqual([]);
    expect(driverChoices(drivers, products, "booking", true)).toEqual([]);
    expect(driverChoices(drivers, products, "plain", true).map((c) => c.driver.name)).toEqual(["edge-snmp"]);
  });

  it("skips the credentials and the test, and is ready with no driver chosen", () => {
    expect(stepsFor(true).map((s) => s.key)).toEqual(["product", "where", "endpoint", "done"]);
    expect(stepsFor(false)).toEqual(STEPS);
    expect(stepReady("endpoint", { ...emptyDraft(), product: "booking" }, undefined, true)).toBe(true);
    expect(stepReady("endpoint", { ...emptyDraft(), product: "booking" }, undefined)).toBe(false);
  });
});

describe("splitInputs", () => {
  it("puts the secret inputs on the credentials step and the rest on the endpoint step", () => {
    const s = splitInputs(driver("x", snmpInputs));
    expect(s.params.map((i) => i.name)).toEqual(["host", "port"]);
    expect(s.secrets.map((i) => i.name)).toEqual(["community"]);
  });
  it("is empty for no driver", () => {
    expect(splitInputs(undefined)).toEqual({ params: [], secrets: [] });
  });
});

describe("secretOptions", () => {
  it("offers only the secrets of the kind the input takes, named by their owner", () => {
    const secrets = [
      { id: uuidFor("s1"), name: "sim-community", label: "Sim community", secret_type: "snmp-community", owner_kind: "platform", fields: [] },
      { id: uuidFor("s2"), name: "room-community", secret_type: "snmp-community", owner_kind: "location", owner_name: "hq", fields: [] },
      { id: uuidFor("s3"), name: "login", secret_type: "http-basic", owner_kind: "platform", fields: [] },
    ];
    expect(secretOptions(secrets, "snmp-community")).toEqual([
      { value: "sim-community", label: "Sim community", detail: "sim-community, platform" },
      { value: "room-community", label: "room-community", detail: "room-community, location hq" },
    ]);
  });
});

describe("slotsFor", () => {
  const slot = (name: string, accepted: string[] | null, pinned: string[] | null = null) =>
    ({ name, label: name, accepted_types: accepted, pinned_products: pinned, assigned: 0, assigned_to: [], from_standard: true, quorum: 1 }) as never;
  it("keeps the slots a product of this type may fill, an ancestor type included", () => {
    const got = slotsFor([slot("display", ["display"]), slot("any", null), slot("amp", ["amplifier"]), slot("dev", ["device"]), slot("pinned", null, ["other"])], product("edge-55", "display"), types);
    expect(got.map((s) => s.name)).toEqual(["display", "any", "dev"]);
  });
  it("leaves out a slot that holds systems: no component fills one", () => {
    const systemsSlot = { ...(slot("half", []) as object), holds: "systems" } as never;
    expect(slotsFor([slot("display", ["display"]), systemsSlot], product("edge-55", "display"), types).map((s) => s.name)).toEqual(["display"]);
  });
});

describe("inheritedLocation", () => {
  it("is the system's place, by uuid, until issue 878 makes the server inherit it", () => {
    expect(inheritedLocation([{ id: "sys", label: "Room", location_id: "loc-1" }] as never, "sys")).toBe("loc-1");
    expect(inheritedLocation([{ id: "sys", label: "Room" }] as never, "sys")).toBe("");
    expect(inheritedLocation([], "")).toBe("");
  });
});

describe("simChoice", () => {
  it("reads the driver attach a simulated device would get, address and inputs filled", () => {
    const plan = { outpost: "edge-hq", product: "edge-55", address: "127.60.0.9", endpoints: [{ driver: "edge-snmp", inputs: { host: "127.60.0.9", port: "161", community: "sim-community" } }] };
    expect(simChoice(plan)).toEqual({ outpost: "edge-hq", address: "127.60.0.9", driver: "edge-snmp", inputs: { host: "127.60.0.9", port: "161", community: "sim-community" } });
  });
  it("is nothing when the simulator can only be probed", () => {
    expect(simChoice({ outpost: "edge-hq", product: "x", address: "127.60.0.9", endpoints: [{ transport: "tcp", target: "127.60.0.9:80" }] })).toBeNull();
  });
});

describe("withoutSimulated", () => {
  const sim = { outpost: "edge-hq", address: "127.60.0.9", driver: "edge-snmp", inputs: { host: "127.60.0.9", port: "161", community: "sim-community" } };
  it("drops the inputs the simulation filled and keeps the ones the operator typed", () => {
    expect(withoutSimulated({ host: "127.60.0.9", port: "1161", community: "sim-community" }, sim)).toEqual({ port: "1161" });
  });
  it("keeps a host the operator typed", () => {
    expect(withoutSimulated({ host: "10.0.0.5" }, sim)).toEqual({ host: "10.0.0.5" });
  });
});

describe("stepReady", () => {
  const d = (over: Partial<FlowDraft>): FlowDraft => ({ ...emptyDraft(), ...over });
  const edge = driver("edge-snmp", snmpInputs);
  it("needs a product to leave the first step", () => {
    expect(stepReady("product", d({}), undefined)).toBe(false);
    expect(stepReady("product", d({ product: "edge-55" }), undefined)).toBe(true);
  });
  it("needs a system before a slot", () => {
    expect(stepReady("where", d({}), undefined)).toBe(true);
    expect(stepReady("where", d({ slot: "display" }), undefined)).toBe(false);
  });
  it("needs a driver and every required parameter on the endpoint step, and no pin (#3514)", () => {
    expect(stepReady("endpoint", d({ driver: "edge-snmp", outpost: "edge-hq" }), edge)).toBe(false);
    expect(stepReady("endpoint", d({ driver: "edge-snmp", outpost: "edge-hq", inputs: { host: "10.0.0.5" } }), edge)).toBe(true);
    expect(stepReady("endpoint", d({ driver: "edge-snmp", inputs: { host: "10.0.0.5" } }), edge)).toBe(true);
    expect(stepReady("endpoint", d({ outpost: "edge-hq", inputs: { host: "10.0.0.5" } }), edge)).toBe(false);
  });
  it("needs every required credential on the credentials step", () => {
    expect(stepReady("credentials", d({ inputs: { host: "h" } }), edge)).toBe(false);
    expect(stepReady("credentials", d({ inputs: { host: "h", community: "sim-community" } }), edge)).toBe(true);
  });
});

describe("failureStep", () => {
  it("sends a refused login back to the credentials", () => {
    expect(failureStep({ kind: "gated", title: "", reason: "auth: the agent answered authorizationError for the community" })).toBe("credentials");
    expect(failureStep({ kind: "failed", title: "", reason: "401 Unauthorized: the login was refused" })).toBe("credentials");
  });
  it("sends anything else back to the endpoint: the address, the port, the outpost", () => {
    expect(failureStep({ kind: "timeout", title: "", reason: "no answer" })).toBe("endpoint");
    expect(failureStep({ kind: "no-outpost", title: "", reason: "not connected" })).toBe("endpoint");
    expect(failureStep({ kind: "gated", title: "", reason: "unreachable" })).toBe("endpoint");
  });
});

function fakeIO(fail?: "component" | "slot" | "endpoint"): FlowIO & { log: string[] } {
  const log: string[] = [];
  return {
    log,
    createComponent: vi.fn(async (b) => {
      log.push(`create component ${b.product} system=${b.system ?? ""} location=${b.location ?? ""}`);
      if (fail === "component") throw new Error("refused");
      return { id: "c-1" };
    }),
    assignSlot: vi.fn(async (system, slot, component) => {
      log.push(`assign ${system}/${slot} ${component}`);
      if (fail === "slot") throw new Error("slot refused");
    }),
    createEndpoint: vi.fn(async (b) => {
      log.push(`create endpoint ${b.driver} on ${b.component} via ${b.outpost ?? (b.pinned_to_server ? "the server" : "no one")} ${JSON.stringify(b.inputs)}`);
      if (fail === "endpoint") throw new Error("endpoint refused");
      return { id: "e-1" };
    }),
    deleteEndpoint: vi.fn(async (id) => void log.push(`delete endpoint ${id}`)),
    deleteComponent: vi.fn(async (id) => void log.push(`delete component ${id}`)),
    finishAdding: vi.fn(async (id) => void log.push(`finish adding ${id}`)),
  };
}

const full: FlowDraft = {
  ...emptyDraft(),
  product: "edge-55",
  name: "",
  label: "Lobby display",
  expectedName: "display-3",
  system: "sys-1",
  slot: "display",
  location: "loc-1",
  outpost: "edge-hq",
  driver: "edge-snmp",
  inputs: { host: " 127.60.0.9 ", port: "", community: "sim-community" },
};

describe("commitFlow", () => {
  it("creates the component in its system and place, fills the slot, then attaches the driver", async () => {
    const io = fakeIO();
    const made = await commitFlow(full, io);
    expect(made).toEqual({ component: "c-1", endpoint: "e-1" });
    expect(io.log).toEqual([
      "create component edge-55 system=sys-1 location=loc-1",
      "assign sys-1/display c-1",
      'create endpoint edge-snmp on c-1 via edge-hq {"host":"127.60.0.9","community":"sim-community"}',
    ]);
    expect(io.createComponent).toHaveBeenCalledWith(expect.objectContaining({ name: undefined, expected_name: "display-3", label: "Lobby display" }));
  });

  it("pins the endpoint to the server when the server is picked, never sending the picker's placeholder as an outpost (#3513)", async () => {
    const io = fakeIO();
    await commitFlow({ ...full, outpost: SERVER_PIN }, io);
    const body = vi.mocked(io.createEndpoint).mock.calls[0][0];
    expect(body.outpost).toBeUndefined();
    expect(body.pinned_to_server).toBe(true);
  });

  it("makes no endpoint when the draft names no driver (#3633)", async () => {
    const io = fakeIO();
    expect(await commitFlow({ ...full, driver: "", inputs: {} }, io)).toEqual({ component: "c-1" });
    expect(io.createEndpoint).not.toHaveBeenCalled();
    expect(io.log).toContain("assign sys-1/display c-1");
  });

  it("takes the component back out when the endpoint is refused, so a failed commit leaves nothing", async () => {
    const io = fakeIO("endpoint");
    await expect(commitFlow(full, io)).rejects.toThrow("endpoint refused");
    expect(io.log.at(-1)).toBe("delete component c-1");
    expect(io.deleteEndpoint).not.toHaveBeenCalled();
  });

  it("takes the component back out when its slot is refused", async () => {
    const io = fakeIO("slot");
    await expect(commitFlow(full, io)).rejects.toThrow("slot refused");
    expect(io.log.at(-1)).toBe("delete component c-1");
    expect(io.createEndpoint).not.toHaveBeenCalled();
  });

  it("creates nothing more when the component itself is refused", async () => {
    const io = fakeIO("component");
    await expect(commitFlow(full, io)).rejects.toThrow("refused");
    expect(io.deleteComponent).not.toHaveBeenCalled();
  });
});

// Two operators adding a simulated device at once can be planned one address
// (#2557): the server refuses the second attach with a 409 naming the address,
// and the flow plans again and commits again without the operator retyping.
const taken = (addr: string) => ({ status: 409, title: "Conflict", detail: `simulated address ${addr} is already taken by another component` });
const takenNamed = (addr: string) => ({ status: 409, title: "Conflict", detail: `simulated address ${addr} is already taken by component display-1` });

describe("isSimAddressTaken", () => {
  it("reads the server's 409 naming a simulated address, with or without its holder", () => {
    expect(isSimAddressTaken(takenNamed("127.60.0.9"))).toBe(true);
    expect(isSimAddressTaken(taken("127.60.0.9"))).toBe(true);
  });
  it("is not any other refusal", () => {
    expect(isSimAddressTaken({ status: 409, detail: "an endpoint of that transport already exists on this component" })).toBe(false);
    expect(isSimAddressTaken({ status: 422, detail: "simulated address 127.60.0.9 is already taken by another component" })).toBe(false);
    expect(isSimAddressTaken(new Error("boom"))).toBe(false);
    expect(isSimAddressTaken(null)).toBe(false);
  });
});

describe("commitReplanning", () => {
  it("plans again after a taken address and commits the fresh address, leaving no component behind", async () => {
    const io = fakeIO();
    let first = true;
    vi.mocked(io.createEndpoint).mockImplementation(async (b) => {
      if (first) {
        first = false;
        throw taken("127.60.0.9");
      }
      io.log.push(`create endpoint ${b.driver} on ${b.component} ${JSON.stringify(b.inputs)}`);
      return { id: "e-2" };
    });
    const replan = vi.fn(async (d: FlowDraft) => ({ ...d, inputs: { ...d.inputs, host: "127.60.0.10" } }));
    const made = await commitReplanning(full, io, replan);
    expect(made.endpoint).toBe("e-2");
    expect(replan).toHaveBeenCalledTimes(1);
    expect(io.log).toContain("delete component c-1");
    expect(io.log.at(-1)).toContain('"host":"127.60.0.10"');
  });

  it("does not plan again for any other refusal", async () => {
    const io = fakeIO("endpoint");
    const replan = vi.fn(async (d: FlowDraft) => d);
    await expect(commitReplanning(full, io, replan)).rejects.toThrow("endpoint refused");
    expect(replan).not.toHaveBeenCalled();
  });

  it("gives up and throws the refusal after a few plans that keep losing the race", async () => {
    const io = fakeIO();
    vi.mocked(io.createEndpoint).mockRejectedValue(taken("127.60.0.9"));
    const replan = vi.fn(async (d: FlowDraft) => d);
    await expect(commitReplanning(full, io, replan)).rejects.toMatchObject({ status: 409 });
    expect(replan).toHaveBeenCalledTimes(3);
  });
});

// The page makes the component before the operator is done, so it marks it as
// being added and the server removes it if the page never finishes (#3546): a
// closed tab or a reload runs no cleanup in the browser.
describe("being added", () => {
  it("creates the component marked as being added", async () => {
    const io = fakeIO();
    await commitFlow(full, io);
    expect(io.createComponent).toHaveBeenCalledWith(expect.objectContaining({ being_added: true }));
  });

  it("finishing clears the mark on the component it made", async () => {
    const io = fakeIO();
    await finishAdding({ component: "c-1", endpoint: "e-1" }, io);
    expect(io.log).toEqual(["finish adding c-1"]);
  });
});

describe("undoCreated", () => {
  it("deletes the endpoint before its component, since a component with endpoints refuses its delete", async () => {
    const io = fakeIO();
    await undoCreated({ component: "c-1", endpoint: "e-1" }, io);
    expect(io.log).toEqual(["delete endpoint e-1", "delete component c-1"]);
  });
});

// A lab runs an outpost per site (#2933): the simulated device is planned on
// the outpost at the component's site, never whichever outpost the simulation
// read lists first, or the device's endpoint lands on an outpost whose
// simulator does not serve it.
describe("simOutpostFor", () => {
  const locations = [
    { id: uuidFor("hq"), name: "hq" },
    { id: uuidFor("tower"), name: "hq-tower", parent_id: uuidFor("hq") },
    { id: uuidFor("floor"), name: "hq-tower-13", parent_id: uuidFor("tower") },
    { id: uuidFor("room"), name: "hq-tower-13-01", parent_id: uuidFor("floor") },
    { id: uuidFor("branch"), name: "branch-01" },
    { id: uuidFor("branch-room"), name: "branch-01-main-2-01", parent_id: uuidFor("branch") },
  ];
  const outposts = [
    { name: "edge-branch-01", location: "branch-01" },
    { name: "edge-hq", location: "hq" },
  ];
  const sim = [
    { outpost: "edge-branch-01", connected: true },
    { outpost: "edge-hq", connected: true },
  ];
  it("picks the outpost at the component's site, however deep the room", () => {
    expect(simOutpostFor(sim, outposts, locations, uuidFor("room"))).toBe("edge-hq");
    expect(simOutpostFor(sim, outposts, locations, uuidFor("branch-room"))).toBe("edge-branch-01");
  });
  it("prefers the outpost the device will be collected by when it is connected (#3514)", () => {
    expect(simOutpostFor(sim, outposts, locations, uuidFor("room"), "edge-branch-01")).toBe("edge-branch-01");
    expect(simOutpostFor(sim, outposts, locations, uuidFor("room"), "not-connected")).toBe("edge-hq");
    expect(simOutpostFor(sim, outposts, locations, uuidFor("room"), "")).toBe("edge-hq");
  });
  it("falls back to a connected outpost when no outpost sits above the place", () => {
    expect(simOutpostFor(sim, outposts, locations, "")).toBe("edge-branch-01");
    expect(simOutpostFor([{ outpost: "edge-hq", connected: false }, { outpost: "edge-branch-01", connected: true }], outposts, locations, uuidFor("room"))).toBe("edge-branch-01");
  });
});

// #3514: with no pin the endpoint takes what its location gives, so the
// collector is the pin when there is one, else the inherited outpost.
describe("collectorOf", () => {
  it("is the pinned outpost, the server for the server pin, else what is inherited", () => {
    expect(collectorOf("edge-hq", { outpost: "other", source: "platform" })).toBe("edge-hq");
    expect(collectorOf(SERVER_PIN, { outpost: "other", source: "platform" })).toBe("");
    expect(collectorOf("", { outpost: "other", source: "platform" })).toBe("other");
    expect(collectorOf("", { source: "default" })).toBe("");
  });
});

// #3871: which drivers the test step runs before anything is saved, and what
// that test sends.
describe("testsBeforeSaving", () => {
  const poll = { name: "identity", schedule: { every: "30s" }, request: {}, emits: [] };
  const drv = (spec: Driver["spec"]): Driver => ({ id: uuidFor("d-test"), name: "d", label: "D", namespace: "builtin", official: true, spec });
  it.each([
    ["an http driver on an outpost", drv({ version: 1, transport: "http", polls: [poll] }), "edge-hq", false, true],
    ["an snmp driver on an outpost", drv({ version: 1, transport: "snmp", polls: [poll] }), "edge-hq", false, true],
    ["a tcp line with no session", drv({ version: 1, transport: "tcp", polls: [poll] }), "edge-hq", false, true],
    ["a tcp driver that holds a session", drv({ version: 1, transport: "tcp", session: { login: [] }, polls: [poll] }), "edge-hq", false, false],
    ["a telnet driver", drv({ version: 1, transport: "telnet", polls: [poll] }), "edge-hq", false, false],
    ["a driver the server collects", drv({ version: 1, transport: "http", collector: "server", polls: [poll] }), "edge-hq", false, false],
    ["an endpoint the server would collect", drv({ version: 1, transport: "http", polls: [poll] }), "", false, false],
    ["a simulated device", drv({ version: 1, transport: "snmp", polls: [poll] }), "edge-hq", true, false],
    ["a driver with no polls", drv({ version: 1, transport: "http" }), "edge-hq", false, false],
  ])("%s: %s", (_name, d, collector, simulated, want) => {
    expect(testsBeforeSaving(d, collector, simulated)).toBe(want);
  });
  it("is false with no driver", () => {
    expect(testsBeforeSaving(undefined, "edge-hq", false)).toBe(false);
  });
});

describe("testBody", () => {
  const d: FlowDraft = { ...emptyDraft(), product: "boreal-edge-55", location: "l-1", driver: "boreal-edge-snmp", inputs: { host: " 10.0.0.5 ", port: "", community: "sim-community" } };
  it("sends the place, product, driver and the filled inputs, with no pin", () => {
    expect(testBody(d)).toEqual({ location: "l-1", product: "boreal-edge-55", driver: "boreal-edge-snmp", outpost: undefined, inputs: { host: "10.0.0.5", community: "sim-community" } });
  });
  it("sends an outpost pin, but not the server pin", () => {
    expect(testBody({ ...d, outpost: "edge-hq" }).outpost).toBe("edge-hq");
    expect(testBody({ ...d, outpost: SERVER_PIN }).outpost).toBeUndefined();
  });
  it("leaves out a place the draft has none of", () => {
    expect(testBody({ ...d, location: "" }).location).toBeUndefined();
  });
  it("filledInputs trims and drops the empty", () => {
    expect(filledInputs({ a: " x ", b: "  ", c: "" })).toEqual({ a: "x" });
  });
});

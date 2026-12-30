import { revalidated } from "../lib/read";
import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor, cleanup, within } from "../testing/render";
import ContractEditor from "./ContractEditor";
import { type ClassifierKind, type ClassifierProperty } from "../lib/classifier_properties";
import { type ClassifierMetric } from "../lib/classifier_metrics";
import { type PropertyRow } from "../lib/properties";
import { type MetricRow } from "../lib/metric_types";
import { type Me } from "../lib/auth";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { answerConfirms } from "../lib/confirm.testkit";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Server } from "../testing/server";

// One editor curates the declared-properties contract of all three classifiers: a
// product (for its components), a standard (for the systems conforming to it), and
// a location type (for the locations of that type). These cover the two arcs the
// product editor's own test does not, plus the seam itself: the kind picks the API
// route, the authorization resource, and the copy. A fake server answers
// the contract, the catalog and the caller; the PUT / DELETE writes land on it
// where a test drives them.
//
// The mount hosts the editor inside a blade edit slot, as the pages do: the
// controls are edit-state affordances (#621), so the default mount enters edit
// mode; `editing: false` witnesses the read state.
const contract: ClassifierProperty[] = [
  { property_type_name: "seat_count", property_type_id: "seat_count-id", required: true },
  { property_type_name: "display_count", property_type_id: "display_count-id", default_value: 2, required: false },
];

const catalog: PropertyRow[] = [
  { name: "seat_count", data_type: "int", label: "Seat count", namespace: "builtin", official: true },
  { name: "display_count", data_type: "int", label: "Display count", namespace: "builtin", official: true },
  { name: "has_camera", data_type: "bool", label: "Has camera", namespace: "builtin", official: true },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
// A reader of everything: it can see a contract but never write one.
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };

const plural = { product: "products", standard: "standards", "location-type": "location-types" } as const;
const base = (kind: ClassifierKind) => `/${plural[kind]}/local/meeting-room`;

type Lane = "property" | "metric";

// What the API answers for one classifier's contract, the catalog its picker
// reads, and the caller. A write answers as the server does and the contract
// read keeps answering the same lines.
function api(kind: ClassifierKind, lane: Lane, me: Me, lines: unknown[], catalog: unknown[], over: Record<string, unknown> = {}) {
  const word = lane === "metric" ? "metrics" : "properties";
  return serve({
    "/auth/me": me,
    [`/${plural[kind]}/{namespace}/{id}/${word}`]: { [word]: lines },
    [lane === "metric" ? "/metric-types" : "/property-types"]: { [lane === "metric" ? "metric_types" : "properties"]: catalog },
    ...over,
  });
}

function host(server: Server, kind: ClassifierKind, opts: { lane?: Lane; official?: boolean; editing?: boolean }) {
  const edit = createEditSlot();
  if (opts.editing ?? true) edit.begin();
  const result = render(() => (
    <BladeEditContext value={edit}>
      <ContractEditor namespace="local" classifier={kind} lane={opts.lane} id="meeting-room" official={opts.official ?? false} />
    </BladeEditContext>
  ));
  return { ...result, edit, server };
}

async function mount(kind: ClassifierKind, opts: { me?: Me; official?: boolean; lines?: ClassifierProperty[]; editing?: boolean; over?: Record<string, unknown> } = {}) {
  const server = api(kind, "property", opts.me ?? owner, opts.lines ?? contract, catalog, opts.over);
  const r = host(server, kind, opts);
  await server.settle();
  return r;
}

describe("ContractEditor on a standard", () => {
  it("lists each declared property with its default and required marker", async () => {
    const { getByText } = await mount("standard");
    expect(getByText("Declared properties")).toBeTruthy();
    expect(getByText("the standard contract")).toBeTruthy();
    // The copy names what conforms to a standard: a system, not a component.
    expect(getByText(/A system conforming to this standard inherits/)).toBeTruthy();
    expect(getByText("seat_count")).toBeTruthy();
    expect(getByText("2")).toBeTruthy(); // the declared default
    expect(getByText("no default")).toBeTruthy();
    expect(getByText("required")).toBeTruthy();
    expect(getByText("optional")).toBeTruthy();
  });

  it("declares a picked catalog property, PUTting to the standards contract route", async () => {
    const put = "PUT /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
    const { getByLabelText, server } = await mount("standard", {
      over: { [put]: reply({ property_type_name: "has_camera", property_type_id: "has_camera-id", default_value: true, required: false }) },
    });
    // Only the properties NOT already declared are offered.
    const picker = getByLabelText("Property to declare") as HTMLSelectElement;
    expect(Array.from(picker.options).map((o) => o.value)).toEqual(["", "has_camera"]);

    fireEvent.change(picker, { target: { value: "has_camera" } });
    fireEvent.input(getByLabelText("Default for the new property"), { target: { value: "true" } });
    fireEvent.click(getByLabelText("Declare property"));

    const calls = () => server.callsTo("PUT", `${base("standard")}/properties/builtin/has_camera`);
    await waitFor(() => expect(calls()).toHaveLength(1));
    expect(calls()[0].body).toEqual({ required: false, default_value: true }); // coerced to bool
  });

  it("edits a line in place, PATCHing only the revised default", async () => {
    const patch = "PATCH /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
    const { getByLabelText, server } = await mount("standard", {
      over: { [patch]: reply({ property_type_name: "display_count", property_type_id: "display_count-id", default_value: 3, required: false }) },
    });
    fireEvent.click(getByLabelText("Edit display_count"));
    const input = getByLabelText("Default for display_count") as HTMLInputElement;
    expect(input.value).toBe("2"); // seeded from the declared default
    fireEvent.input(input, { target: { value: "3" } });
    fireEvent.click(getByLabelText("Save display_count"));

    const calls = () => server.callsTo("PATCH", `${base("standard")}/properties/builtin/display_count`);
    await waitFor(() => expect(calls()).toHaveLength(1));
    expect(calls()[0].body).toEqual({ update_mask: ["default_value"], default_value: 3 });
  });

  it("withdraws a line after confirmation, calling DELETE", async () => {
    const confirmSpy = answerConfirms(true);
    const del = "DELETE /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
    const { getByLabelText, server } = await mount("standard", { over: { [del]: reply(null, 204) } });
    fireEvent.click(getByLabelText("Withdraw seat_count"));

    await waitFor(() => expect(server.callsTo("DELETE", `${base("standard")}/properties/builtin/seat_count`)).toHaveLength(1));
    expect(confirmSpy.mock.calls[0][0]).toContain("standard's contract"); // the copy names the classifier
  });

  it("renders an official standard's contract read-only", async () => {
    const { getByText, queryByLabelText } = await mount("standard", { official: true });
    expect(getByText("seat_count")).toBeTruthy(); // the list still renders
    expect(getByText("official, read-only")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit seat_count")).toBeNull();
    expect(queryByLabelText("Withdraw seat_count")).toBeNull();
  });

  it("hides the write controls from a user without standard:update", async () => {
    const { getByText, queryByLabelText } = await mount("standard", { me: reader });
    expect(getByText("seat_count")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit seat_count")).toBeNull();
    expect(queryByLabelText("Withdraw seat_count")).toBeNull();
  });

  // The blade model (#621): outside blade edit mode the panel is facts alone,
  // whatever the caller may do; the pencil is the one route to the controls.
  it("renders the contract as facts alone while the blade is in read mode", async () => {
    const { getByText, queryByLabelText } = await mount("standard", { editing: false });
    expect(getByText("seat_count")).toBeTruthy();
    expect(getByText("2")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit seat_count")).toBeNull();
    expect(queryByLabelText("Withdraw seat_count")).toBeNull();
  });

  it("shows the empty state when a standard declares nothing", async () => {
    const { getByText } = await mount("standard", { lines: [] });
    expect(getByText("This standard declares no properties.")).toBeTruthy();
  });
});

describe("ContractEditor on a location type", () => {
  it("speaks location-type language over the location-types route", async () => {
    const put = "PUT /location-types/{namespace}/{id}/properties/{property_namespace}/{property}";
    const { getByText, getByLabelText, server } = await mount("location-type", {
      over: { [put]: reply({ property_type_name: "has_camera", property_type_id: "has_camera-id", required: true }) },
    });
    expect(getByText("the location type contract")).toBeTruthy();
    expect(getByText(/A location of this type inherits/)).toBeTruthy();

    fireEvent.change(getByLabelText("Property to declare"), { target: { value: "has_camera" } });
    fireEvent.click(getByLabelText("Declare property"));

    await waitFor(() => expect(server.callsTo("PUT", `${base("location-type")}/properties/builtin/has_camera`)).toHaveLength(1));
  });

  // A location type's contract is part of the location_type catalog, so the
  // server gates it on location_type:update, not location:update. A user
  // holding only location writes must not see the write controls.
  it("gates its write controls on location_type:update, not location:update", async () => {
    const locationWriter: Me = { user: { id: "l", kind: "person" }, permissions: ["*:read", "location:update", "location:delete"], fleet_permissions: ["*:read", "location:update", "location:delete"], grants: [] };
    const typeWriter: Me = { user: { id: "t", kind: "person" }, permissions: ["*:read", "location_type:update", "location_type:delete"], fleet_permissions: ["*:read", "location_type:update", "location_type:delete"], grants: [] };
    expect((await mount("location-type", { me: locationWriter })).queryByLabelText("Property to declare")).toBeNull();
    // Each person is a fresh page: the router keeps the first person's reads for a moment.
    cleanup();
    expect((await mount("location-type", { me: typeWriter })).getByLabelText("Property to declare")).toBeTruthy();
  });

  it("shows the empty state when a location type declares nothing", async () => {
    const { getByText } = await mount("location-type", { lines: [] });
    expect(getByText("This location type declares no properties.")).toBeTruthy();
  });
});

// The metric lane: the same editor over the metric contract routes and the
// metric catalog. The lane switches the data layer, the copy, and the picker's
// catalog; the row mechanics (PUT upsert, DELETE withdraw, official read-only)
// are shared with the property lane.
const metricContract: ClassifierMetric[] = [
  { metric_type_name: "icmp-rtt-avg", metric_type_id: "icmp-rtt-avg-id", default_value: 10.5, required: true },
  { metric_type_name: "ssh-handshake-time", metric_type_id: "ssh-handshake-time-id", required: false },
];

const metricCatalog: MetricRow[] = [
  { name: "icmp-rtt-avg", data_type: "float", label: "ICMP RTT (avg)", namespace: "builtin", official: true },
  { name: "ssh-handshake-time", data_type: "float", label: "SSH Handshake Time", namespace: "builtin", official: true },
  { name: "tcp-connect-time", data_type: "float", label: "TCP Connect Time", namespace: "builtin", official: true },
];

async function mountMetric(kind: ClassifierKind, opts: { me?: Me; official?: boolean; lines?: ClassifierMetric[]; editing?: boolean; over?: Record<string, unknown> } = {}) {
  const server = api(kind, "metric", opts.me ?? owner, opts.lines ?? metricContract, metricCatalog, opts.over);
  const r = host(server, kind, { ...opts, lane: "metric" });
  await server.settle();
  return r;
}

describe("ContractEditor's metric lane", () => {
  it("lists each declared metric with its default and required marker", async () => {
    const { getByText } = await mountMetric("product");
    expect(getByText("Declared metrics")).toBeTruthy();
    expect(getByText("the product contract")).toBeTruthy();
    // The copy speaks the metric lane: the value side is the series, not an
    // override typed on a detail page.
    expect(getByText(/A component of this product carries every metric declared here/)).toBeTruthy();
    expect(getByText("icmp-rtt-avg")).toBeTruthy();
    expect(getByText("10.5")).toBeTruthy(); // the declared default
    expect(getByText("no default")).toBeTruthy();
    expect(getByText("required")).toBeTruthy();
    expect(getByText("optional")).toBeTruthy();
  });

  it("declares a picked catalog metric, PUTting to the products metric route", async () => {
    const put = "PUT /products/{namespace}/{id}/metrics/{metric_namespace}/{metric}";
    const { getByLabelText, server } = await mountMetric("product", {
      over: { [put]: reply({ metric_type_name: "tcp-connect-time", metric_type_id: "tcp-connect-time-id", default_value: 42, required: false }) },
    });
    // Only the metrics NOT already declared are offered.
    const picker = getByLabelText("Metric to declare") as HTMLSelectElement;
    expect(Array.from(picker.options).map((o) => o.value)).toEqual(["", "tcp-connect-time"]);

    fireEvent.change(picker, { target: { value: "tcp-connect-time" } });
    fireEvent.input(getByLabelText("Default for the new metric"), { target: { value: "42" } });
    fireEvent.click(getByLabelText("Declare metric"));

    const calls = () => server.callsTo("PUT", `${base("product")}/metrics/builtin/tcp-connect-time`);
    await waitFor(() => expect(calls()).toHaveLength(1));
    expect(calls()[0].body).toEqual({ required: false, default_value: 42 }); // coerced to number
  });

  it("withdraws a line after confirmation, calling DELETE on the standards metric route", async () => {
    const confirmSpy = answerConfirms(true);
    const del = "DELETE /standards/{namespace}/{id}/metrics/{metric_namespace}/{metric}";
    const { getByLabelText, server } = await mountMetric("standard", { over: { [del]: reply(null, 204) } });
    fireEvent.click(getByLabelText("Withdraw icmp-rtt-avg"));

    await waitFor(() => expect(server.callsTo("DELETE", `${base("standard")}/metrics/builtin/icmp-rtt-avg`)).toHaveLength(1));
    expect(confirmSpy.mock.calls[0][0]).toContain("standard's contract"); // the copy names the classifier
  });

  // #1434: a line binds its catalog row by uuid, so withdrawing a line bound to
  // the shipped builtin row reaches builtin, though the operator's local row of the same
  // name is what the bare name would read.
  it("withdraws a line bound to a shadowed builtin metric under builtin, not the local row of its name", async () => {
    answerConfirms(true);
    const del = "DELETE /products/{namespace}/{id}/metrics/{metric_namespace}/{metric}";
    const { getByLabelText, server } = await mountMetric("product", {
      lines: [{ metric_type_name: "room-temperature", metric_type_id: uuidFor("rt-og"), required: false }],
      over: {
        [del]: reply(null, 204),
        "/metric-types": { metric_types: [
          { id: uuidFor("rt-og"), name: "room-temperature", data_type: "float", namespace: "builtin", official: true },
          { id: uuidFor("rt-local"), name: "room-temperature", data_type: "float", namespace: "local", official: false },
        ] },
      },
    });
    fireEvent.click(getByLabelText("Withdraw room-temperature"));
    await waitFor(() => expect(server.callsTo("DELETE", `${base("product")}/metrics/builtin/room-temperature`)).toHaveLength(1));
  });

  // A contract may declare both builtin/x and local/x: two lines of one name, each
  // listed under its namespace and each withdrawn as itself.
  it("keeps two lines of one name apart, withdrawing the local one under local", async () => {
    answerConfirms(true);
    const del = "DELETE /products/{namespace}/{id}/metrics/{metric_namespace}/{metric}";
    const { container, getAllByLabelText, server } = await mountMetric("product", {
      lines: [
        { metric_type_name: "room-temperature", metric_type_id: uuidFor("rt-og"), required: false },
        { metric_type_name: "room-temperature", metric_type_id: uuidFor("rt-local"), required: true },
      ],
      over: {
        [del]: reply(null, 204),
        "/metric-types": { metric_types: [
          { id: uuidFor("rt-og"), name: "room-temperature", data_type: "float", namespace: "builtin", official: true },
          { id: uuidFor("rt-local"), name: "room-temperature", data_type: "int", namespace: "local", official: false },
        ] },
      },
    });
    const keys = [...container.querySelectorAll("[data-catalog-key]")].map((el) => el.getAttribute("data-catalog-key"));
    expect(keys).toEqual(["builtin/room-temperature", "local/room-temperature"]);
    fireEvent.click(getAllByLabelText("Withdraw room-temperature")[1]);
    await waitFor(() => expect(server.callsTo("DELETE", `${base("product")}/metrics/local/room-temperature`)).toHaveLength(1));
  });

  // The picker names a row exactly where builtin and local share a name: with
  // local/x declared, builtin/x is still offered, by its address, and declared under
  // builtin with builtin's data type.
  it("offers builtin/x beside a declared local/x and declares it under builtin", async () => {
    const put = "PUT /products/{namespace}/{id}/metrics/{metric_namespace}/{metric}";
    const { getByLabelText, server } = await mountMetric("product", {
      lines: [{ metric_type_name: "room-temperature", metric_type_id: uuidFor("rt-local"), required: false }],
      over: {
        [put]: reply({ metric_type_name: "room-temperature", metric_type_id: uuidFor("rt-og"), required: false }),
        "/metric-types": { metric_types: [
          { id: uuidFor("rt-og"), name: "room-temperature", data_type: "float", namespace: "builtin", official: true },
          { id: uuidFor("rt-local"), name: "room-temperature", data_type: "int", namespace: "local", official: false },
        ] },
      },
    });
    const picker = getByLabelText("Metric to declare") as HTMLSelectElement;
    expect(Array.from(picker.options).map((o) => o.value)).toEqual(["", "builtin/room-temperature"]);
    fireEvent.change(picker, { target: { value: "builtin/room-temperature" } });
    const def = getByLabelText("Default for the new metric") as HTMLInputElement;
    expect(def.placeholder).toContain("float");
    fireEvent.input(def, { target: { value: "21.5" } });
    fireEvent.click(getByLabelText("Declare metric"));
    const calls = () => server.callsTo("PUT", `${base("product")}/metrics/builtin/room-temperature`);
    await waitFor(() => expect(calls()).toHaveLength(1));
    expect(calls()[0].body).toEqual({ required: false, default_value: 21.5 });
  });

  it("renders an official classifier's metric contract read-only", async () => {
    const { getByText, queryByLabelText } = await mountMetric("product", { official: true });
    expect(getByText("icmp-rtt-avg")).toBeTruthy(); // the list still renders
    expect(getByText("official, read-only")).toBeTruthy();
    expect(queryByLabelText("Metric to declare")).toBeNull();
    expect(queryByLabelText("Edit icmp-rtt-avg")).toBeNull();
    expect(queryByLabelText("Withdraw icmp-rtt-avg")).toBeNull();
  });

  it("shows the metric empty state when a location type declares nothing", async () => {
    const { getByText } = await mountMetric("location-type", { lines: [] });
    expect(getByText("This location type declares no metrics.")).toBeTruthy();
  });

  // The blade model (#621) holds on this lane too: read mode is facts alone.
  it("renders the metric contract as facts alone while the blade is in read mode", async () => {
    const { getByText, queryByLabelText } = await mountMetric("product", { editing: false });
    expect(getByText("icmp-rtt-avg")).toBeTruthy();
    expect(getByText("10.5")).toBeTruthy();
    expect(queryByLabelText("Metric to declare")).toBeNull();
    expect(queryByLabelText("Edit icmp-rtt-avg")).toBeNull();
    expect(queryByLabelText("Withdraw icmp-rtt-avg")).toBeNull();
  });
});

// Leaving blade edit mode discards the panel's open drafts (#621's review):
// a draft typed before Cancel must not resurrect pre-filled on the next
// pencil press, where a reflexive confirm click would PUT it.
describe("ContractEditor drafts die with the edit session", () => {
  it("closes an open row edit and clears the add draft when edit mode ends", async () => {
    const { edit, getByLabelText, queryByLabelText } = await mount("standard");
    fireEvent.click(getByLabelText("Edit seat_count"));
    const input = getByLabelText("Default for seat_count") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "999" } });
    const picker = getByLabelText("Property to declare") as HTMLSelectElement;
    fireEvent.change(picker, { target: { value: "has_camera" } });
    edit.cancel();
    await Promise.resolve();
    expect(queryByLabelText("Default for seat_count")).toBeNull();
    edit.begin();
    await Promise.resolve();
    expect(queryByLabelText("Default for seat_count")).toBeNull();
    expect((getByLabelText("Property to declare") as HTMLSelectElement).value).toBe("");
  });
});

// Two people have the standard open (#4208). This page is the older one, so what
// it sends is all it may write.
describe("ContractEditor saves only what changed", () => {
  const PATCH = "PATCH /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
  const line = { property_type_name: "display_count", property_type_id: "display_count-id", default_value: 2, required: false };
  const path = `${base("standard")}/properties/builtin/display_count`;

  async function open(answer: (n: number) => unknown = () => line) {
    let n = 0;
    const r = await mount("standard", { over: { [PATCH]: () => answer(++n) } });
    fireEvent.click(r.getByLabelText("Edit display_count"));
    const calls = () => r.server.callsTo("PATCH", path);
    const save = () => r.getByLabelText("Save display_count") as HTMLButtonElement;
    const type = (v: string) => fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: v } });
    const require = () => fireEvent.click(within(save().parentElement as HTMLElement).getByRole("checkbox"));
    return { ...r, calls, save, type, require };
  }

  it("sends required alone, not the default the page opened with", async () => {
    const r = await open();
    r.require();
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(1));
    expect(r.calls()[0].body).toEqual({ update_mask: ["required"], required: true });
  });

  it("clears the default by naming it with no value", async () => {
    const r = await open();
    r.type("");
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(1));
    expect(r.calls()[0].body).toEqual({ update_mask: ["default_value"] });
  });

  it("sends nothing, and closes, when nothing changed", async () => {
    const r = await open();
    fireEvent.click(r.save());
    await waitFor(() => expect(r.queryByLabelText("Save display_count")).toBeNull());
    expect(r.calls()).toHaveLength(0);
  });

  it("sends the same change again after a refusal, and no more", async () => {
    const r = await open((n) => (n === 1 ? reply({ status: 409, detail: "standard property not found" }, 409) : line));
    r.type("9");
    fireEvent.click(r.save());
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("standard property not found"));
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(2));
    expect(r.calls()[1].body).toEqual(r.calls()[0].body);
  });

  it("keeps what is typed during a save, and sends only that next", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    const r = await open((n) => (n === 1 ? gate.then(() => line) : line));
    r.type("9");
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(1));
    r.require();
    land();
    await waitFor(() => expect(r.save().getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(2));
    expect(r.calls()[1].body).toEqual({ update_mask: ["required"], required: true });
  });

  it("leaves another line's form open when an earlier save lands", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    const r = await open(() => gate.then(() => line));
    r.type("9");
    fireEvent.click(r.save());
    await waitFor(() => expect(r.calls()).toHaveLength(1));
    fireEvent.click(r.getByLabelText("Cancel"));
    fireEvent.click(r.getByLabelText("Edit seat_count"));
    land();
    await r.server.settle();
    expect(r.getByLabelText("Save seat_count")).toBeTruthy();
  });
});

// The same rule for a contract line (#4208).
describe("ContractEditor knows what its own save wrote", () => {
  const PATCH = "PATCH /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
  const LIST = "/standards/{namespace}/{id}/properties";
  const written = { ...contract[1], default_value: 9 };
  const path = `${base("standard")}/properties/builtin/display_count`;
  const reReads = {
    "is slow": () => new Promise<never>(() => {}),
    "fails": () => reply({ status: 500, detail: "down" }, 500),
  };

  const echo = (req: { body: unknown }) => ({ ...written, ...(req.body as object) });

  async function setUp(again: () => unknown, answer: (req: { body: unknown }) => unknown = echo) {
    let reads = 0;
    const r = await mount("standard", { over: { [LIST]: () => (++reads === 1 ? { properties: contract } : again()), [PATCH]: answer } });
    const edit = () => r.getByLabelText("Edit display_count") as HTMLButtonElement;
    const input = () => r.getByLabelText("Default for display_count") as HTMLInputElement;
    const save = (v: string) => {
      fireEvent.input(input(), { target: { value: v } });
      fireEvent.click(r.getByLabelText("Save display_count"));
    };
    return { ...r, edit, input, save, calls: () => r.server.callsTo("PATCH", path) };
  }

  for (const [how, again] of Object.entries(reReads)) {
    it(`sends the old default put back when the re-read ${how}`, async () => {
      const r = await setUp(again);
      fireEvent.click(r.edit());
      r.save("9");
      await waitFor(() => expect(r.queryByLabelText("Save display_count")).toBeNull());
      fireEvent.click(r.edit());
      expect(r.input().value).toBe("9");
      r.save("2");
      await waitFor(() => expect(r.calls()).toHaveLength(2));
      expect(r.calls()[1].body).toEqual({ update_mask: ["default_value"], default_value: 2 });
      await waitFor(() => expect(r.queryByLabelText("Save display_count")).toBeNull());
      fireEvent.click(r.edit());
      expect(r.input().value).toBe("2");
    });
  }

  it("does not open a form on a line whose save is still out", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    const r = await setUp(() => new Promise<never>(() => {}), () => gate.then(() => written));
    fireEvent.click(r.edit());
    r.save("9");
    fireEvent.click(r.getByLabelText("Cancel"));
    expect(r.edit().getAttribute("aria-disabled")).toBe("true");
    land();
    await waitFor(() => expect(r.edit().getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(r.edit());
    expect(r.input().value).toBe("9");
  });

  it("reads the lines again when the line is not found, and still says why", async () => {
    const r = await setUp(() => ({ properties: [contract[0]] }), () => reply({ status: 404, detail: "standard property not found" }, 404));
    fireEvent.click(r.edit());
    r.save("9");
    await waitFor(() => expect(r.queryByText("display_count")).toBeNull());
    expect(r.getByRole("alert").textContent).toBe("display_count: standard property not found. What you typed was not saved.");
  });
});

describe("ContractEditor closes a line that is gone", () => {
  const LIST = "/standards/{namespace}/{id}/properties";
  const PATCH = "PATCH /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
  const DEL = "DELETE /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
  const without = [contract[0]];
  const back = [contract[0], { ...contract[1], default_value: 7 }];

  async function setUp() {
    answerConfirms(true);
    let now: ClassifierProperty[] = contract;
    const r = await mount("standard", {
      over: {
        [LIST]: () => ({ properties: now }),
        [PATCH]: () => reply({ status: 404, detail: "standard property not found" }, 404),
        [DEL]: () => reply(null, 204),
      },
    });
    const type = (v: string) => fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: v } });
    const readAgain = async (lines: ClassifierProperty[]) => {
      now = lines;
      fireEvent.click(r.getByLabelText("Withdraw seat_count"));
      await r.server.settle();
    };
    return { ...r, type, readAgain, lines: (next: ClassifierProperty[]) => (now = next) };
  }

  it("stays closed when a line that was not found is declared again, naming it once", async () => {
    const r = await setUp();
    fireEvent.click(r.getByLabelText("Edit display_count"));
    r.type("9");
    r.lines(without);
    fireEvent.click(r.getByLabelText("Save display_count"));
    await waitFor(() => expect(r.queryByText("display_count")).toBeNull());
    expect(r.getByRole("alert").textContent).toBe("display_count: standard property not found. What you typed was not saved.");
    await r.readAgain(back);
    await waitFor(() => expect(r.getByLabelText("Edit display_count")).toBeTruthy());
    expect(r.queryByLabelText("Save display_count")).toBeNull();
    expect(r.queryByRole("alert")).toBeNull();
  });

  it("closes the form, and says so, when a read shows the open line is gone", async () => {
    const r = await setUp();
    fireEvent.click(r.getByLabelText("Edit display_count"));
    r.type("9");
    await r.readAgain(without);
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("display_count: this line was removed. What you typed was not saved."));
    await r.readAgain(back);
    await waitFor(() => expect(r.getByLabelText("Edit display_count")).toBeTruthy());
    expect(r.queryByLabelText("Save display_count")).toBeNull();
  });

  it("says nothing when the person withdraws the line they are editing", async () => {
    answerConfirms(true);
    let now: ClassifierProperty[] = contract;
    const r = await mount("standard", {
      over: {
        [LIST]: () => ({ properties: now }),
        [DEL]: () => ((now = without), reply(null, 204)),
      },
    });
    fireEvent.click(r.getByLabelText("Edit display_count"));
    fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: "9" } });
    fireEvent.click(r.getByLabelText("Withdraw display_count"));
    await waitFor(() => expect(r.queryByText("display_count")).toBeNull());
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
  });
});

describe("ContractEditor: what the gone-row message may claim", () => {
  const gate = () => {
    let answer!: (v: unknown) => void;
    const held = new Promise<unknown>((r) => (answer = r));
    return { held, answer };
  };
  async function setUp(routes: { patch?: () => unknown; del?: () => unknown }) {
    answerConfirms(true);
    let now: ClassifierProperty[] = contract;
    const r = await mount("standard", {
      over: {
        "/standards/{namespace}/{id}/properties": () => ({ properties: now }),
        ...(routes.patch && { "PATCH /standards/{namespace}/{id}/properties/{property_namespace}/{property}": routes.patch }),
        ...(routes.del && { "DELETE /standards/{namespace}/{id}/properties/{property_namespace}/{property}": routes.del }),
      },
    });
    const type = () => {
      fireEvent.click(r.getByLabelText("Edit display_count"));
      fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: "9" } });
    };
    return {
      ...r,
      drop: () => (now = [contract[0]]),
      typeAndSave: () => (type(), fireEvent.click(r.getByLabelText("Save display_count"))),
      typeAndWithdraw: () => (type(), fireEvent.click(r.getByLabelText("Withdraw display_count"))),
    };
  }
  const removed = "display_count: this line was removed.";
  const unsaved = `${removed} What you typed was not saved.`;

  it("says nothing while the person's own withdraw is out, whatever is read", async () => {
    const del = gate();
    const r = await setUp({ del: () => del.held });
    r.typeAndWithdraw();
    r.drop();
    await revalidated();
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
    del.answer(reply(null, 204));
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
  });

  it("says it after all when that withdraw fails and the row is gone", async () => {
    const del = gate();
    const r = await setUp({ del: () => del.held });
    r.typeAndWithdraw();
    r.drop();
    await revalidated();
    await r.server.settle();
    del.answer(reply({ status: 404, detail: "not found" }, 404));
    await waitFor(() => expect(r.getByText(unsaved)).toBeTruthy());
  });

  it("says only that the row was removed while its save is out", async () => {
    const save = gate();
    const r = await setUp({ patch: () => save.held });
    r.typeAndSave();
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe(removed));
    // Answered, so the row is not left saving for the next test.
    save.answer(reply({ status: 404, detail: "not found" }, 404));
    await r.server.settle();
  });

  it.each([
    ["got no answer", true],
    ["is still out", false],
  ])("says newer typing was not saved when the save %s", async (_, answered) => {
    const save = gate();
    const r = await setUp({ patch: () => (answered ? reply({ status: 504, detail: "gateway timeout" }, 504) : save.held) });
    r.typeAndSave();
    await r.server.settle();
    fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: "8" } });
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.getByText(unsaved)).toBeTruthy());
    save.answer(reply({ status: 404, detail: "not found" }, 404));
    await r.server.settle();
  });

  it("says only that the row was removed when its save got no answer", async () => {
    const r = await setUp({ patch: () => reply({ status: 504, detail: "gateway timeout" }, 504) });
    r.typeAndSave();
    await r.server.settle();
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.queryByLabelText("Default for display_count")).toBeNull());
    expect(r.getByText(removed)).toBeTruthy();
    expect(r.queryByText(unsaved)).toBeNull();
  });
});

// Two namespaces may declare one name, so a line is told apart by more than it.
describe("ContractEditor with two lines of one name", () => {
  it("still says the open one was removed while the other's withdraw is out", async () => {
    answerConfirms(true);
    const theirs = { ...contract[1], property_type_id: "local-display_count-id" };
    const rows = [...catalog.map((c) => (c.name === "display_count" ? { ...c, id: "display_count-id" } : c)), { ...catalog[1], id: "local-display_count-id", namespace: "local", official: false }];
    let now: ClassifierProperty[] = [contract[1], theirs];
    const DEL = "DELETE /standards/{namespace}/{id}/properties/{property_namespace}/{property}";
    let release!: (v: unknown) => void;
    const held = new Promise<unknown>((r) => (release = r));
    const r = await mount("standard", {
      over: { "/standards/{namespace}/{id}/properties": () => ({ properties: now }), "/properties": { properties: rows }, [DEL]: () => held },
    });
    fireEvent.click(r.getAllByLabelText("Edit display_count")[1]);
    fireEvent.input(r.getByLabelText("Default for display_count"), { target: { value: "9" } });
    fireEvent.click(r.getAllByLabelText("Withdraw display_count")[0]);
    await r.server.settle();
    now = [contract[1]];
    await revalidated();
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("display_count: this line was removed. What you typed was not saved."));
    release(reply(null, 204));
    await r.server.settle();
  });
});

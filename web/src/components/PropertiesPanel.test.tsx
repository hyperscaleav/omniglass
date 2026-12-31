import { saveWait } from "../lib/leave_guard";
import { ownerPropertiesKeys } from "../lib/component_properties";
import { revalidated } from "../lib/read";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, within, flush, waitFor } from "../testing/render";
import type { JSX } from "@solidjs/web";
import PropertiesPanel, { propertyResolutionBlade, propertyBladeId } from "./PropertiesPanel";
import { type EffectiveProperty } from "../lib/component_properties";
import { createEditSlot, type BladeEdit } from "../lib/blades";
import { type Me } from "../lib/auth";
import { serve, reply } from "../testing/server";

// The panel resolves a component's properties against its product's contract and
// keeps what the component declares off-contract in its own group. The fake server
// answers the rows and the set / clear writes.
const seed: EffectiveProperty[] = [
  // On contract, not overridden: the contract default is what applies.
  { property_type_name: "display.diagonal_in", property_type_id: "display.diagonal_in-id", label: "Diagonal inches", data_type: "int", required: false, is_set: false, from_contract: true, default_value: 55, value: 55,
    value_origin: { kind: "default", label: "contract default", summary: "The contract default." } },
  // On contract, overridden: the component's value wins over the default.
  { property_type_name: "display.resolution", property_type_id: "display.resolution-id", label: "Resolution", data_type: "string", required: false, is_set: true, from_contract: true, default_value: "1920x1080", set_value: "3840x2160", value: "3840x2160", value_id: "v-res",
    value_origin: { kind: "declared", label: "declared", summary: "Declared by an operator." } },
  // On contract and required: always overridden, and it must carry a value.
  { property_type_name: "net.hostname", property_type_id: "net.hostname-id", label: "Hostname", data_type: "string", required: true, is_set: true, from_contract: true, set_value: "disp-1.hq", value: "disp-1.hq", value_id: "v-host" },
  // Off contract: set directly on this component, declared by no product.
  { property_type_name: "mount.height_cm", property_type_id: "mount.height_cm-id", label: "Mount height", data_type: "int", required: false, is_set: true, from_contract: false, set_value: 210, value: 210, value_id: "v-mount" },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

// What the API answers for disp-1: its effective properties, and the writes.
function api(rows: EffectiveProperty[]) {
  return serve({
    "/auth/me": owner,
    "/components/{name}/properties": { component: "disp-1", properties: rows },
    "PUT /components/{name}/properties/{property}": { component: "disp-1", property_type_name: "x", property_type_id: "x-id", value: null, value_id: "v" },
    "DELETE /components/{name}/properties/{property}": () => new Response(null, { status: 204 }),
  });
}

async function mount(rows: EffectiveProperty[] = seed, edit?: BladeEdit) {
  const server = api(rows);
  const r = render(() => <PropertiesPanel component="disp-1" edit={edit} onOpen={() => {}} />);
  await server.settle();
  return { ...r, server };
}

// The read row is the label's own row; the edit cell wraps the label row and the
// input below it.
const readRow = (label: HTMLElement) => label.closest("div") as HTMLElement;
const editCell = (label: HTMLElement) => (label.closest("div") as HTMLElement).parentElement as HTMLElement;

// Every write the panel made, in order, so a test asserts the API calls rather than
// the panel's internals.
const writes = (server: ReturnType<typeof serve>, method: string) => server.calls.filter((c) => c.method === method);

describe("PropertiesPanel", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows the contract default on a property the component has not overridden", async () => {
    const { getByText } = await mount();
    const row = readRow(getByText("Diagonal inches"));
    expect(within(row).getByText("55").className).toContain("text-base-content/70"); // inherited, muted
    expect(within(row).queryByLabelText("override")).toBeNull(); // no dot: the default applies
  });

  it("shows the component's own value, with the override dot, on an overridden property", async () => {
    const { getByText, queryByText } = await mount();
    const row = readRow(getByText("Resolution"));
    expect(within(row).getByLabelText("override")).toBeTruthy(); // the accent dot
    expect(within(row).getByText("3840x2160").className).toContain("text-primary");
    expect(queryByText("1920x1080")).toBeNull(); // the shadowed default is not in the scan row
  });

  it("groups an off-contract property apart and says what makes it off contract", async () => {
    const { getByRole, getByText } = await mount();
    const offContract = getByRole("group", { name: /off contract/i });
    expect(within(offContract).getByText("Mount height")).toBeTruthy();
    expect(within(offContract).queryByText("Diagonal inches")).toBeNull(); // contract rows stay above
    expect(getByText(/not declared by its product/i)).toBeTruthy();
  });

  // A property a calc rule writes (#999, #1018) reads as calculated: a row of
  // its own, not editable (nothing declares it, so there is nothing to
  // override or clear), linked to the rule that derived it; a contract
  // property whose value a rule computed links to it too.
  it("shows a calculated property apart, read-only, linked to its calc rule", async () => {
    const ruleID = "11111111-1111-7111-8111-111111111111";
    const rows: EffectiveProperty[] = [
      ...seed,
      { property_type_name: "busy-flag", property_type_id: "busy-flag-id", label: "Busy", data_type: "bool", required: false, is_set: false, from_contract: false, value: true, source_rule: "busy", source_rule_id: ruleID,
        value_origin: { kind: "calculated", label: "calc rule busy", summary: "Calculated by calc rule busy.", rule: "busy", rule_id: ruleID } },
      { property_type_name: "room.state", property_type_id: "room.state-id", label: "Room state", data_type: "string", required: false, is_set: false, from_contract: true, value: "in-use", source_rule: "room-state", source_rule_id: ruleID,
        value_origin: { kind: "calculated", label: "calc rule room-state", summary: "Calculated by calc rule room-state.", rule: "room-state", rule_id: ruleID } },
    ];
    const server = api(rows);
    const { getByRole, getByText } = render(() => <PropertiesPanel component="disp-1" onOpen={() => {}} />);
    await server.settle();
    const calc = getByRole("group", { name: /calculated/i });
    expect(within(calc).getByText("Busy")).toBeTruthy();
    expect(within(calc).getByText("true")).toBeTruthy();
    expect(within(calc).getByRole("link", { name: "busy" }).getAttribute("href")).toBe(`/calc-rules?open=${ruleID}`);
    expect(within(getByRole("group", { name: /off contract/i })).queryByText("Busy")).toBeNull();
    const contractRow = getByText("Room state").closest("[data-property]") as HTMLElement;
    expect(within(contractRow).getByRole("link", { name: "room-state" })).toBeTruthy();
  });

  // A key the component only observes or was told (#1297) has no declared or
  // calculated value to edit: it stands in the Reconciliation panel, which reads
  // the same rows, and stays out of this one, so it is not offered as an empty
  // off-contract override, and an owner with only such keys lists nothing here.
  it("leaves out a property that is only observed or told", async () => {
    const observed: EffectiveProperty = {
      property_type_name: "serial-number", property_type_id: "serial-number-id", label: "Serial number", data_type: "string",
      required: false, is_set: false, from_contract: false,
      reconciliation: { want: null, told: null, is: "SN-42", is_instance: "", is_source: "panel-ip", drift: false },
    };
    const { queryByText, getByRole, unmount } = await mount([...seed, observed]);
    expect(queryByText("Serial number")).toBeNull();
    expect(getByRole("group", { name: /off contract/i })).toBeTruthy();
    unmount();
    // The Reconciliation table lists it, so this panel does not claim that
    // nothing resolves beside it (#2439).
    const empty = await mount([observed]);
    expect(empty.queryByText("Serial number")).toBeNull();
    expect(empty.queryByText(/Nothing resolves for this component yet/)).toBeNull();
  });

  // The empty state teaches where properties come from without asserting WHY none
  // resolved: the panel only sees an empty list, so it cannot tell a productless
  // component from a product that declares nothing, and must not claim either.
  it("explains where properties come from when nothing resolves", async () => {
    const { getByText, queryByText } = await mount([]);
    expect(getByText(/come from the product it is an instance of/i)).toBeTruthy();
    expect(queryByText(/no product contract/i)).toBeNull();
  });

  it("blocks the Save when a required property is left empty, before writing anything", async () => {
    const edit = createEditSlot();
    const { getByDisplayValue, getByText, server } = await mount(seed, edit);
    edit.begin();
    flush();

    // Hostname is required, so it is locked overridden; emptying it fails the flush.
    fireEvent.input(getByDisplayValue("disp-1.hq"), { target: { value: "" } });
    await expect(edit.save()).rejects.toThrow(/required/i);

    expect(getByText("This value is required")).toBeTruthy();
    expect(server.calls.filter((c) => c.method === "PUT" || c.method === "DELETE")).toEqual([]);
  });

  it("sets what changed and clears what was toggled off on Save", async () => {
    const edit = createEditSlot();
    const { getByText, server } = await mount(seed, edit);
    edit.begin();
    flush();

    // Override the inherited contract default with a value of this component's own.
    const diagonal = editCell(getByText("Diagonal inches"));
    fireEvent.click(within(diagonal).getByRole("checkbox")); // Override on
    fireEvent.input(within(diagonal).getByRole("spinbutton"), { target: { value: "65" } });

    // Drop the override on Resolution: it falls back to the contract default.
    const resolution = editCell(getByText("Resolution"));
    fireEvent.click(within(resolution).getByRole("checkbox")); // Override off

    await edit.save();

    const puts = writes(server, "PUT");
    expect(puts.length).toBe(1); // untouched rows are not rewritten
    expect(puts[0].path).toBe("/components/disp-1/properties/display.diagonal_in");
    expect(puts[0].body).toEqual({ value: 65 }); // coerced to its data_type

    const deletes = writes(server, "DELETE");
    expect(deletes.length).toBe(1);
    expect(deletes[0].path).toBe("/components/disp-1/properties/display.resolution");
  });

  // A required property whose contract carries a default is already satisfied by
  // that default, so it must stay inheritable. Forcing the override on would pin a
  // redundant copy of the default onto the component on the next Save, and the
  // component would silently stop following the product when the default changed.
  it("leaves a required property that has a contract default inheriting, and writes nothing for it", async () => {
    const requiredWithDefault: EffectiveProperty[] = [
      { property_type_name: "net.domain", property_type_id: "net.domain-id", label: "Domain", data_type: "string", required: true, is_set: false, from_contract: true, default_value: "hq.example", value: "hq.example" },
    ];
    const edit = createEditSlot();
    const { getByText, server } = await mount(requiredWithDefault, edit);
    edit.begin();
    flush();

    // The override switch is off (the default applies) and is operable, unlike a
    // required property with nothing to inherit.
    const domain = editCell(getByText("Domain"));
    expect((within(domain).getByRole("checkbox") as HTMLInputElement).checked).toBe(false);

    await edit.save(); // the default satisfies required, so the Save commits

    expect(server.calls.filter((c) => c.method === "PUT" || c.method === "DELETE")).toEqual([]);
  });
});

// The drill-in re-resolves the property from the blade id (component + property
// name) and renders the deepest-wins chain, which is where the contract and the
// component's own value are told apart step by step.
const Body = propertyResolutionBlade.Body;

async function withCache(ui: () => JSX.Element) {
  const server = api(seed);
  const r = render(ui);
  await server.settle();
  return r;
}

const chainRow = (badge: HTMLElement) => badge.closest("div") as HTMLElement;

describe("propertyResolutionBlade", () => {
  it("shadows the contract default once the component overrides it", async () => {
    const { getByText } = await withCache(() => <Body id={propertyBladeId("disp-1", "display.resolution")} />);
    const def = getByText("contract default");
    expect(def.className).toContain("badge-ghost");
    expect(chainRow(def).querySelector(".line-through")).toBeTruthy();
    expect(chainRow(def).textContent).toContain("1920x1080");

    const comp = getByText("this component");
    expect(comp.className).toContain("badge-primary");
    expect(chainRow(comp).textContent).toContain("3840x2160");
  });

  it("makes the contract default the winner when the component has not overridden", async () => {
    const { getByText } = await withCache(() => <Body id={propertyBladeId("disp-1", "display.diagonal_in")} />);
    expect(getByText("contract default").className).toContain("badge-primary");
    expect(getByText("not set")).toBeTruthy();
    expect(getByText("on contract")).toBeTruthy();
  });

  it("an off-contract property has no contract step to fall back to", async () => {
    const { getByText } = await withCache(() => <Body id={propertyBladeId("disp-1", "mount.height_cm")} />);
    expect(getByText("off contract")).toBeTruthy();
    expect(getByText(/does not declare this property/i)).toBeTruthy();
    expect(getByText(/clearing it removes the value/i)).toBeTruthy();
  });
});

// The empty line claims nothing resolves, so it never shows while the owner
// has rows the Reconciliation table lists from the same read (#2439).
describe("PropertiesPanel empty line", () => {
  afterEach(() => vi.restoreAllMocks());
  const told: EffectiveProperty = { property_type_name: "power.state", property_type_id: "p-id", label: "Power", data_type: "string", required: false, is_set: false, from_contract: false, value: null, reconciliation: { want: null, told: "on", is: "on", is_instance: "ep-1", drift: false } } as unknown as EffectiveProperty;

  it("is absent when the owner has reconciled rows", async () => {
    const { queryByText } = await mount([told]);
    expect(queryByText(/Nothing resolves for this component yet/)).toBeNull();
  });

  it("shows when the owner has no rows at all", async () => {
    const { getByText } = await mount([]);
    expect(getByText(/Nothing resolves for this component yet/)).toBeTruthy();
  });
});

describe("PropertiesPanel origins (#2864)", () => {
  const rowOf = (c: HTMLElement, name: string) => c.querySelector(`[data-property="${name}"]`) as HTMLElement;

  it("says on each property row whether its value is declared or the contract default", async () => {
    const { container } = await mount();
    const declared = within(rowOf(container, "display.resolution")).getByTestId("value-origin");
    // Quiet: no origin text on the row; the sentence is the mark's name and tooltip.
    expect(declared.textContent).toBe("");
    expect(rowOf(container, "display.resolution").textContent).not.toContain("declared");
    expect(declared.getAttribute("aria-label")).toBe("Declared by an operator.");
    const def = within(rowOf(container, "display.diagonal_in")).getByTestId("value-origin");
    expect(def.textContent).toBe("");
    expect(def.getAttribute("aria-label")).toBe("The contract default.");
  });

  it("shows no origin under a blank value", async () => {
    const blank = { property_type_name: "display.serial", property_type_id: "display.serial-id", label: "Serial", data_type: "string", required: false, is_set: false, from_contract: true,
      value_origin: { kind: "collected", label: "panel-ip", summary: "Collected by panel-ip.", endpoint: "panel-ip" } };
    const { container } = await mount([blank as EffectiveProperty]);
    expect(within(rowOf(container, "display.serial")).queryByTestId("value-origin")).toBeNull();
  });

  it("states the origin as a line in the property's detail blade", async () => {
    const { getByTestId } = await withCache(() => <Body id={propertyBladeId("disp-1", "display.resolution")} />);
    expect(getByTestId("value-origin-line").textContent).toContain("Declared by an operator.");
  });
});

// A contract property a poll has read stands at what was read (#3343), so
// nothing on the panel may call it the contract default.
describe("PropertiesPanel on a polled property", () => {
  afterEach(() => vi.restoreAllMocks());

  const poll = { kind: "polled" as const, label: "boreal, poll identity", summary: "Read by boreal's identity poll over http." };
  const reported = (extra: Partial<EffectiveProperty>): EffectiveProperty => ({
    property_type_name: "model-number", property_type_id: "model-number-id", label: "Model number", data_type: "string", required: false,
    is_set: false, from_contract: true, value: "SW-8", value_origin: poll,
    reconciliation: { want: null, told: null, is: "SW-8", is_instance: "http", is_source: "http", drift: false, is_origin: poll },
    ...extra,
  });

  it("marks the value reported, not default, while editing", async () => {
    const edit = createEditSlot();
    const { getByText } = await mount([reported({ default_value: "M-0" })], edit);
    edit.begin();
    flush();
    const cell = editCell(getByText("Model number"));
    expect(within(cell).getByText("SW-8")).toBeTruthy();
    expect(within(cell).getByText("reported")).toBeTruthy();
    expect(within(cell).queryByText("default")).toBeNull();
  });

  it("does not save a reading as the required value nobody typed", async () => {
    const edit = createEditSlot();
    const { server, getByPlaceholderText } = await mount([reported({ required: true })], edit);
    edit.begin();
    flush();
    expect((getByPlaceholderText("reported: SW-8") as HTMLInputElement).value).toBe("");
    await expect(edit.save()).rejects.toThrow("required property is missing");
    expect(writes(server, "PUT")).toEqual([]);
  });

  it("shows the reading as what stands in the drill-in, not the default", async () => {
    const server = api([reported({ default_value: "M-0" })]);
    const { getByText } = render(() => <Body id={propertyBladeId("disp-1", "model-number")} />);
    await server.settle();
    expect(getByText("contract default").className).toContain("badge-ghost");
    const row = chainRow(getByText("reported"));
    expect(getByText("reported").className).toContain("badge-primary");
    expect(row.textContent).toContain("SW-8");
  });
});

// A value typed for a property nothing declares is still sent when someone
// else clears the row before Save (#4203).
describe("PropertiesPanel while the properties are read again (#4203)", () => {
  async function editing() {
    const edit = createEditSlot();
    const m = await mount(seed, edit);
    edit.begin();
    flush();
    const cleared = async () => {
      m.server.set("/components/{name}/properties", { component: "disp-1", properties: seed.filter((p) => p.property_type_name !== "mount.height_cm") });
      await revalidated(ownerPropertiesKeys("component", "disp-1"));
      await m.server.settle();
    };
    return { ...m, edit, cleared };
  }

  it("keeps a typed value whose row someone else cleared, and Save sends it", async () => {
    const { getByDisplayValue, server, edit, cleared } = await editing();
    fireEvent.input(getByDisplayValue("210"), { target: { value: "250" } });
    await cleared();
    expect(getByDisplayValue("250")).toBeTruthy();
    await edit.save();
    const put = writes(server, "PUT").filter((c) => c.path.includes("mount.height_cm"));
    expect(put.map((c) => c.body)).toEqual([{ value: 250 }]);
  });

  it("drops a row nothing was typed in, and does not set it again", async () => {
    const { queryByDisplayValue, server, edit, cleared } = await editing();
    await cleared();
    expect(queryByDisplayValue("210")).toBeNull();
    await edit.save();
    expect(writes(server, "PUT").filter((c) => c.path.includes("mount.height_cm"))).toEqual([]);
  });

  for (const typed of ["typed more", ""]) {
    it(`keeps a property ${typed ? "typed into" : "emptied"} while it is being saved`, async () => {
      const edit = createEditSlot();
      const { getByDisplayValue, server } = await mount(seed, edit);
      let answer!: () => void;
      const wait = new Promise<void>((r) => (answer = r));
      server.set("PUT /components/{name}/properties/{property}", async (req: { params: Record<string, string> }) => {
        if (req.params.property === "mount.height_cm") return reply({ title: "Unprocessable", status: 422, detail: "no" }, 422);
        await wait;
        return {};
      });
      edit.begin();
      flush();
      const field = getByDisplayValue("3840x2160") as HTMLInputElement;
      fireEvent.input(field, { target: { value: "1280x720" } });
      fireEvent.input(getByDisplayValue("210"), { target: { value: "250" } });
      const saving = expect(edit.save()).rejects.toBeTruthy();
      fireEvent.input(field, { target: { value: typed } });
      answer();
      await saving;
      await server.settle();
      expect(field.value).toBe(typed);
    });
  }

  it("does not write its own older value over a newer one when Save is pressed again", async () => {
    const edit = createEditSlot();
    const { getByDisplayValue, server } = await mount(seed, edit);
    server.set("PUT /components/{name}/properties/{property}", (req: { params: Record<string, string> }) =>
      req.params.property === "mount.height_cm" ? reply({ title: "Unprocessable", status: 422, detail: "no" }, 422) : {});
    edit.begin();
    flush();
    fireEvent.input(getByDisplayValue("3840x2160"), { target: { value: "1280x720" } });
    fireEvent.input(getByDisplayValue("210"), { target: { value: "250" } });
    await expect(edit.save()).rejects.toBeTruthy();
    server.set("/components/{name}/properties", { component: "disp-1", properties: seed.map((p) => (p.property_type_name === "display.resolution" ? { ...p, set_value: "800x600", value: "800x600" } : p)) });
    await revalidated(ownerPropertiesKeys("component", "disp-1"));
    await server.settle();
    await expect(edit.save()).rejects.toBeTruthy();
    expect(writes(server, "PUT").filter((c) => c.path.includes("display.resolution")).map((c) => c.body)).toEqual([{ value: "1280x720" }]);
  });

  // A box that would save as it was opened is not held: the row shows what is
  // stored, whatever was typed into it and taken back.
  it("shows what is stored after a number written another way", async () => {
    const edit = createEditSlot();
    const { getByDisplayValue, queryByDisplayValue, server } = await mount(seed, edit);
    edit.begin();
    flush();
    fireEvent.input(getByDisplayValue("210"), { target: { value: "210.0" } });
    server.set("/components/{name}/properties", { component: "disp-1", properties: seed.map((p) => (p.property_type_name === "mount.height_cm" ? { ...p, set_value: 300, value: 300 } : p)) });
    await revalidated(ownerPropertiesKeys("component", "disp-1"));
    await server.settle();
    expect(queryByDisplayValue("300")).toBeTruthy();
    await edit.save();
    expect(writes(server, "PUT")).toEqual([]);
  });

  it("clears a value declared as blank when Override is switched off", async () => {
    const edit = createEditSlot();
    const blank = seed.map((p) => (p.property_type_name === "display.resolution" ? { ...p, set_value: "", value: "" } : p));
    const { getByText, server } = await mount(blank, edit);
    edit.begin();
    flush();
    fireEvent.click(within(getByText("Resolution").closest("[data-property]") as HTMLElement).getByRole("checkbox"));
    await edit.save();
    expect(writes(server, "DELETE")).toHaveLength(1);
    expect(writes(server, "PUT")).toEqual([]);
  });

  it("does not set again a contract value typed and put back that someone else cleared", async () => {
    const edit = createEditSlot();
    const { getByDisplayValue, server } = await mount(seed, edit);
    edit.begin();
    flush();
    const input = getByDisplayValue("3840x2160");
    fireEvent.input(input, { target: { value: "1280x720" } });
    fireEvent.input(input, { target: { value: "3840x2160" } });
    server.set("/components/{name}/properties", { component: "disp-1", properties: seed.map((p) => (p.property_type_name === "display.resolution" ? { ...p, is_set: false, set_value: undefined, value: "1920x1080" } : p)) });
    await revalidated(ownerPropertiesKeys("component", "disp-1"));
    await server.settle();
    await edit.save();
    expect(writes(server, "PUT").filter((c) => c.path.includes("display.resolution"))).toEqual([]);
  });

  it("does not set again a value typed and then put back", async () => {
    const { getByDisplayValue, queryByDisplayValue, server, edit, cleared } = await editing();
    const input = getByDisplayValue("210");
    fireEvent.input(input, { target: { value: "250" } });
    fireEvent.input(input, { target: { value: "210" } });
    await cleared();
    expect(queryByDisplayValue("210")).toBeNull();
    await edit.save();
    expect(writes(server, "PUT").filter((c) => c.path.includes("mount.height_cm"))).toEqual([]);
  });
});

// What the form shows when it closes is what is stored (#4404).
describe("a change the panel must not drop (#4404)", () => {
  const flag: EffectiveProperty = { property_type_name: "display.muted", property_type_id: "display.muted-id", label: "Muted", data_type: "bool", required: false, is_set: false, from_contract: true };

  async function editing(rows: EffectiveProperty[]) {
    const edit = createEditSlot();
    const m = await mount(rows, edit);
    edit.begin();
    flush();
    const cell = (label: string) => within(m.getByText(label).closest("[data-property]") as HTMLElement);
    return { ...m, edit, cell };
  }
  const bodies = (server: ReturnType<typeof serve>) => writes(server, "PUT").map((c) => c.body);

  for (const component of ["component", "system", "location"] as const) {
    it(`stores the false a ${component}'s yes or no property shows once Override is on`, async () => {
      const edit = createEditSlot();
      const server = serve({
        "/auth/me": owner,
        [`/${component}s/{name}/properties`]: { properties: [flag] },
        [`PUT /${component}s/{name}/properties/{property}`]: {},
      });
      const r = render(() => <PropertiesPanel {...{ [component]: "one" }} edit={edit} />);
      await server.settle();
      edit.begin();
      flush();
      fireEvent.click(within(r.getByText("Muted").closest("[data-property]") as HTMLElement).getByRole("checkbox", { name: /override/i }));
      await edit.save();
      expect(bodies(server)).toEqual([{ value: false }]);
    });
  }

  it("writes nothing for a yes or no property switched on and off again", async () => {
    const { cell, edit, server } = await editing([flag]);
    fireEvent.click(cell("Muted").getByRole("checkbox", { name: /override/i }));
    flush();
    fireEvent.click(cell("Muted").getAllByRole("checkbox")[0]);
    await edit.save();
    expect(writes(server, "PUT")).toEqual([]);
    expect(writes(server, "DELETE")).toEqual([]);
  });

  const resolution = "display.resolution";
  const gone = seed.map((p) => (p.property_type_name === resolution ? { ...p, is_set: false, set_value: undefined, value: "1920x1080" } : p));
  // The other order: taken back first, cleared after. Nothing of the person's is
  // newer than the clear, so it stands, read or not.
  it("leaves a clear that came after the value was typed back", async () => {
    const { getByDisplayValue, edit, server } = await editing(seed);
    const input = getByDisplayValue("3840x2160") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "1280x720" } });
    fireEvent.input(input, { target: { value: "3840x2160" } });
    await server.settle();
    server.set("/components/{name}/properties", { component: "disp-1", properties: gone });
    await edit.save();
    expect(bodies(server)).toEqual([]);
  });

  for (const read of ["before it is typed back", "only at Save"] as const) {
    it(`stores a value typed back after someone cleared it, the clear read ${read}`, async () => {
      const { getByDisplayValue, edit, server } = await editing(seed);
      const input = getByDisplayValue("3840x2160") as HTMLInputElement;
      fireEvent.input(input, { target: { value: "1280x720" } });
      server.set("/components/{name}/properties", { component: "disp-1", properties: gone });
      if (read === "before it is typed back") {
        await revalidated(ownerPropertiesKeys("component", "disp-1"));
        await server.settle();
      }
      fireEvent.input(input, { target: { value: "3840x2160" } });
      await edit.save();
      expect(bodies(server)).toEqual([{ value: "3840x2160" }]);
    });
  }

  it("does not send again a value it already saved and someone then cleared", async () => {
    const { getByDisplayValue, edit, server } = await editing(seed);
    server.set("PUT /components/{name}/properties/{property}", (req: { params: Record<string, string> }) =>
      req.params.property === "mount.height_cm" ? reply({ title: "Unprocessable", status: 422, detail: "no" }, 422) : {});
    fireEvent.input(getByDisplayValue("3840x2160"), { target: { value: "1280x720" } });
    fireEvent.input(getByDisplayValue("210"), { target: { value: "250" } });
    await expect(edit.save()).rejects.toBeTruthy();
    server.set("/components/{name}/properties", { component: "disp-1", properties: gone });
    await expect(edit.save()).rejects.toBeTruthy();
    expect(writes(server, "PUT").filter((c) => c.path.includes(resolution))).toHaveLength(1);
  });

  it("does not declare a calculated value nobody typed", async () => {
    const calc: EffectiveProperty = { property_type_name: "net.zone", property_type_id: "net.zone-id", label: "Zone", data_type: "string", required: true, is_set: false, from_contract: true, value: "east", source_rule: "zone", source_rule_id: "r-1" };
    const { getByDisplayValue, edit, server } = await editing([calc]);
    const input = getByDisplayValue("east") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "eastx" } });
    fireEvent.input(input, { target: { value: "east" } });
    await edit.save();
    expect(writes(server, "PUT")).toEqual([]);
  });
});

// Typed back to what it was opened on, over a value someone else cleared, then
// refused: still not saved (#4404).
describe("a typed back value whose save is refused (#4404)", () => {
  for (const contract of [true, false]) {
    it(`stays on a ${contract ? "contract" : "off contract"} row and is sent again`, async () => {
      const room: EffectiveProperty = { property_type_name: "room.note", property_type_id: "room.note-id", label: "Note", data_type: "string", required: false, is_set: true, from_contract: contract, value: "old", set_value: "old" };
      let rows: EffectiveProperty[] = [room];
      let refuse = true;
      const edit = createEditSlot();
      const server = serve({
        "/auth/me": owner,
        "/components/{name}/properties": () => ({ component: "disp-1", properties: rows }),
        "PUT /components/{name}/properties/{property}": () => (refuse ? reply({ detail: "refused" }, 422) : {}),
      });
      const r = render(() => <PropertiesPanel component="disp-1" edit={edit} />);
      await server.settle();
      edit.begin();
      flush();
      const input = () => within(r.getByText("Note").closest("[data-property]") as HTMLElement).getByRole("textbox") as HTMLInputElement;
      fireEvent.input(input(), { target: { value: "new" } });
      rows = contract ? [{ ...room, is_set: false, value: undefined, set_value: undefined }] : [];
      await revalidated(ownerPropertiesKeys("component", "disp-1"));
      await server.settle();
      fireEvent.input(input(), { target: { value: "old" } });
      flush();
      expect(edit.dirty()).toBe(true);
      await expect(edit.save()).rejects.toBeTruthy();
      await server.settle();
      expect(input().value).toBe("old");
      expect(edit.dirty()).toBe(true);
      refuse = false;
      await edit.save();
      expect(writes(server, "PUT").map((c) => c.body)).toEqual([{ value: "old" }, { value: "old" }]);
    });
  }
});

// A save sends what it was pressed with, even when the person leaves the edit
// while it is still asking the server something (#4404).
describe("leaving the edit while a property save reads first (#4404)", () => {
  it("still writes what was changed", async () => {
    const note = (name: string): EffectiveProperty => ({ property_type_name: name, property_type_id: `${name}-id`, label: name, data_type: "string", required: false, is_set: true, from_contract: true, value: "old", set_value: "old" });
    const rows = [note("room.note"), note("desk.note")];
    let answer!: () => void;
    let held = false;
    // Built inside the render, so its slow-save timer has an owner.
    let edit!: BladeEdit;
    const server = serve({
      "/auth/me": owner,
      "/components/{name}/properties": () => {
        const body = { component: "disp-1", properties: rows };
        if (!held) return body;
        return new Promise<Response>((r) => (answer = () => r(reply(body))));
      },
      "PUT /components/{name}/properties/{property}": {},
    });
    const r = render(() => {
      edit = createEditSlot();
      return <PropertiesPanel component="disp-1" edit={edit} />;
    });
    await server.settle();
    edit.begin();
    flush();
    const input = (label: string) => within(r.getByText(label).closest("[data-property]") as HTMLElement).getByRole("textbox");
    fireEvent.input(input("room.note"), { target: { value: "new" } });
    // Typed and put back, so the panel asks whether the server still has it, and
    // the save waits for that answer.
    fireEvent.input(input("desk.note"), { target: { value: "other" } });
    held = true;
    fireEvent.input(input("desk.note"), { target: { value: "old" } });
    saveWait.ms = 20;
    try {
      const saving = edit.save();
      await waitFor(() => expect(answer).toBeTruthy());
      // Cancel is refused until the save is slow.
      await waitFor(() => {
        edit.cancel();
        flush();
        expect(edit.editing()).toBe(false);
      });
      held = false;
      answer();
      await saving;
      await server.settle();
    } finally {
      saveWait.ms = 10_000;
    }
    expect(writes(server, "PUT").map((c) => c.body)).toEqual([{ value: "new" }]);
  });
});

// Override turned back on over a value someone else cleared is a change too
// (#4404).
describe("Override back on over a value someone cleared (#4404)", () => {
  // An off contract row leaves with its value, so it has no switch to turn on.
  it("is not saved yet, and Save sends it", async () => {
      const room: EffectiveProperty = { property_type_name: "room.note", property_type_id: "room.note-id", label: "Note", data_type: "string", required: false, is_set: true, from_contract: true, value: "old", set_value: "old" };
      let rows: EffectiveProperty[] = [room];
      const edit = createEditSlot();
      const server = serve({
        "/auth/me": owner,
        "/components/{name}/properties": () => ({ component: "disp-1", properties: rows }),
        "PUT /components/{name}/properties/{property}": {},
      });
      const r = render(() => <PropertiesPanel component="disp-1" edit={edit} />);
      await server.settle();
      edit.begin();
      flush();
      const override = () => within(r.getByText("Note").closest("[data-property]") as HTMLElement).getByRole("checkbox", { name: /override/i });
      const reread = async () => {
        await revalidated(ownerPropertiesKeys("component", "disp-1"));
        await server.settle();
      };
      fireEvent.click(override());
      rows = [{ ...room, is_set: false, value: undefined, set_value: undefined }];
      await reread();
      fireEvent.click(override());
      flush();
      expect(edit.dirty()).toBe(true);
      // A later read that changes the list keeps the row and what it holds.
      rows = [...rows, { ...room, property_type_name: "other", property_type_id: "other-id", label: "Other" }];
      await reread();
      expect(edit.dirty()).toBe(true);
      await edit.save();
      expect(writes(server, "PUT").map((c) => c.body)).toEqual([{ value: "old" }]);
  });
});

// One failed check is that row's failure, not the whole save's (#4518).
describe("a property check that cannot be read (#4518)", () => {
  it("still saves the other rows, and says why on the row", async () => {
    let down = false;
    const edit = createEditSlot();
    const server = serve({
      "/auth/me": owner,
      "/components/{name}/properties": () => {
        if (down) throw new TypeError("Failed to fetch");
        return { component: "disp-1", properties: seed };
      },
      "PUT /components/{name}/properties/{property}": {},
    });
    const r = render(() => <PropertiesPanel component="disp-1" edit={edit} />);
    await server.settle();
    edit.begin();
    flush();
    const res = r.getByDisplayValue("3840x2160");
    fireEvent.input(r.getByDisplayValue("210"), { target: { value: "250" } });
    fireEvent.input(res, { target: { value: "1280x720" } });
    down = true;
    fireEvent.input(res, { target: { value: "3840x2160" } });
    await server.settle();
    await expect(edit.save()).rejects.toBeTruthy();
    flush();
    expect(writes(server, "PUT").map((c) => c.body)).toEqual([{ value: 250 }]);
    const row = r.container.querySelector('[data-property="display.resolution"]') as HTMLElement;
    expect(row.textContent).toContain("The server could not be reached.");
    expect(edit.editing()).toBe(true);
  });
});

// A save with no answer may have stored the value, so the next Save reads what
// is stored before it compares anything with it (#4419).
describe("putting a property back after a save with no answer (#4419)", () => {
  async function lostAnswer(rows: EffectiveProperty[] = seed) {
    let stored = rows;
    let down = false;
    let lose = true;
    const put = (name: string, p: Partial<EffectiveProperty>) =>
      (stored = stored.map((x) => (x.property_type_name === name ? { ...x, ...p } : x)));
    const lost = () => {
      if (!lose) return;
      down = true;
      throw new TypeError("Failed to fetch");
    };
    const edit = createEditSlot();
    const server = serve({
      "/auth/me": owner,
      "/components/{name}/properties": () => {
        if (down) throw new TypeError("Failed to fetch");
        return { component: "disp-1", properties: stored };
      },
      "PUT /components/{name}/properties/{property}": (req: { params: Record<string, string>; body: unknown }) => {
        const { value } = req.body as { value: unknown };
        put(req.params.property, { is_set: true, set_value: value, value });
        lost();
        return {};
      },
      "DELETE /components/{name}/properties/{property}": (req: { params: Record<string, string> }) => {
        const was = stored.find((x) => x.property_type_name === req.params.property)!;
        put(req.params.property, { is_set: false, set_value: undefined, value: was.default_value });
        lost();
        return new Response(null, { status: 204 });
      },
    });
    const r = render(() => <PropertiesPanel component="disp-1" edit={edit} />);
    await server.settle();
    edit.begin();
    flush();
    const back = async () => {
      await server.settle();
      down = false;
      lose = false;
    };
    const sent = () => server.calls.filter((c) => c.method === "PUT" || c.method === "DELETE").map((c) => [c.method, c.body]);
    const read = async () => {
      await revalidated(ownerPropertiesKeys("component", "disp-1"));
      await server.settle();
    };
    return { ...r, server, edit, back, sent, read, set: put, offline: () => (down = true), now: (name: string) => stored.find((x) => x.property_type_name === name)! };
  }
  const resolution = "display.resolution";

  it("stores the old value", async () => {
    const t = await lostAnswer();
    const input = t.getByDisplayValue("3840x2160");
    fireEvent.input(input, { target: { value: "1280x720" } });
    await expect(t.edit.save()).rejects.toBeTruthy();
    await t.back();
    fireEvent.input(input, { target: { value: "3840x2160" } });
    await t.edit.save();
    expect(t.now(resolution).value).toBe("3840x2160");
    expect(t.edit.editing()).toBe(false);
  });

  it("stores the old value after the page has read the new one", async () => {
    const t = await lostAnswer();
    const input = t.getByDisplayValue("3840x2160") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "1280x720" } });
    await expect(t.edit.save()).rejects.toBeTruthy();
    await t.back();
    fireEvent.input(input, { target: { value: "3840x2160" } });
    await t.read();
    expect(input.value).toBe("3840x2160");
    await t.edit.save();
    expect(t.now(resolution).value).toBe("3840x2160");
  });

  it("clears an override that was stored when the switch goes back off", async () => {
    const t = await lostAnswer();
    const cell = () => within(t.getByText("Diagonal inches").closest("[data-property]") as HTMLElement);
    fireEvent.click(cell().getByRole("checkbox"));
    fireEvent.input(cell().getByRole("spinbutton"), { target: { value: "65" } });
    await expect(t.edit.save()).rejects.toBeTruthy();
    await t.back();
    fireEvent.click(cell().getByRole("checkbox"));
    await t.edit.save();
    expect(t.now("display.diagonal_in").is_set).toBe(false);
  });

  it("stays open and says so when it cannot read what is stored", async () => {
    const t = await lostAnswer();
    const input = t.getByDisplayValue("3840x2160");
    fireEvent.input(input, { target: { value: "1280x720" } });
    await expect(t.edit.save()).rejects.toBeTruthy();
    fireEvent.input(input, { target: { value: "3840x2160" } });
    await expect(t.edit.save()).rejects.toThrow(/could not be reached/);
    expect(t.edit.editing()).toBe(true);
    expect(t.sent()).toHaveLength(1);
    await t.back();
    await t.edit.save();
    expect(t.now(resolution).value).toBe("3840x2160");
  });

  it("leaves someone else's value when nothing new is asked for", async () => {
    const t = await lostAnswer();
    fireEvent.input(t.getByDisplayValue("3840x2160"), { target: { value: "1280x720" } });
    await expect(t.edit.save()).rejects.toBeTruthy();
    await t.back();
    t.set(resolution, { set_value: "800x600", value: "800x600" });
    await t.edit.save();
    expect(t.sent()).toHaveLength(1);
  });
});

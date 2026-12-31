import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { cleanup, renderRoutes, fireEvent, screen, waitFor, within } from "../testing/render";
import { useLocation } from "@solidjs/router";
import CreatePage from "./CreatePage";
import { type Template } from "../lib/templates";
import { type Me } from "../lib/auth";
import { type Location } from "../lib/locations";
import { type Standard } from "../lib/standards";
import { uuidFor } from "../lib/testids";
import { toasts, clearToasts } from "../lib/toast";
import { pickTree, treeValue } from "../components/TreeSelect.testkit";
import { reply, serve, type Table } from "../testing/server";

// The fleet create page's ways in (#1329, ADR-3287): from scratch (the default,
// the kind's own form), and for a system from a standard, walking its slots
// (a slot pinning one product comes chosen) and posting POST /systems given
// slots. ?under= is the default location. Locations and components have only
// the scratch form: their templates retired.

const catalog: Template[] = [
  { kind: "standard_template", name: "mr55", label: "Meeting Room 55", standard: { slots: [{ name: "main-display", label: "Main display", quorum: 1 }] } },
];

const hq: Location = { id: uuidFor("l-hq"), name: "hq", label: "HQ", location_type: "campus", path: "hq" };
const west: Location = { id: uuidFor("l-west"), name: "west", label: "West", location_type: "building", parent_id: hq.id, path: "hq.west" };
const mr55: Standard = { id: uuidFor("std-mr55"), name: "mr55", label: "Meeting Room 55", namespace: "local", official: false };

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
// The seeded deploy role over viewer's read floor: no standard:create, no endpoint:create.
const deploy: Me = {
  user: { id: "u-deploy", kind: "person" }, person: { username: "deploy" }, grants: [],
  permissions: ["*:read", ...["location", "system", "component"].flatMap((r) => ["create", "update", "rename", "move"].map((a) => `${r}:${a}`))],
};

let landed = "";
function Landing() {
  const loc = useLocation();
  landed = `${loc.pathname}${loc.search}`;
  return <div data-testid="landed" />;
}

// What each POST answers, by route: the created row. Any other POST answers {}.
type Answers = Record<string, unknown>;

async function mount(path: string, me: Me = admin, standards: Standard[] = [], catalogue = true, answers: Answers = {}) {
  const table: Table = {
    "/templates": { templates: catalog },
    "/auth/me": me,
    "/locations": { locations: [hq, west] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/system-types": { system_types: [{ id: uuidFor("st-board"), name: "board", label: "Board" }] },
    "/components": { components: [] },
    "/outposts": { outposts: [{ name: "lab-outpost", enrolled: true, effective_tags: {} }] },
    "/standards": { standards },
    "/standards/{namespace}/{id}/slots": {
      slots: [
        { id: uuidFor("slot-md"), owner_kind: "standard", name: "main-display", label: "Main Display", quorum: 1, accepted_types: ["display"], pinned_products: ["boreal-edge-55"], position_labels: [] },
        { id: uuidFor("slot-vb"), owner_kind: "standard", name: "video-bar", label: "Video Bar", quorum: 1, accepted_types: ["video-bar"], pinned_products: [], position_labels: [] },
        { id: uuidFor("slot-hv"), owner_kind: "standard", name: "halves", label: "Halves", quorum: 2, accepted_types: [], pinned_products: [], holds: "systems", accepted_standards: [], position_labels: [] },
      ],
    },
    "/drivers": { drivers: [] },
    "/secrets": { secrets: [] },
    "/tags": { tags: [] },
  };
  if (catalogue) {
    table["/products"] = {
      products: [
        { id: uuidFor("p-e55"), name: "boreal-edge-55", label: "Boreal Edge 55", component_type: "display", component_type_id: uuidFor("t-d"), kind: "device", namespace: "local", official: false },
        { id: uuidFor("p-kv"), name: "kestrel-vroom", label: "Kestrel VRoom", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
        { id: uuidFor("p-kx"), name: "kestrel-vroom-x", label: "Kestrel VRoom X", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
      ],
    };
    table["/component-types"] = { component_types: [{ id: uuidFor("t-d"), name: "display", label: "Display" }, { id: uuidFor("t-vb"), name: "video-bar", label: "Video Bar" }] };
  }
  for (const [route, answer] of Object.entries(answers)) table[`POST ${route}`] = () => reply(answer, 201);
  table["POST /systems"] ??= {};
  table["POST /systems:renderLabel"] = {};
  const server = serve(table);
  window.history.pushState({}, "", path);
  landed = "";
  renderRoutes([
    { path: "/systems/create", component: () => <CreatePage kind="system" /> },
    { path: "/locations/create", component: () => <CreatePage kind="location" /> },
    { path: "/components/create", component: () => <CreatePage kind="component" /> },
    { path: "/systems/:id", component: Landing },
    { path: "/locations/:id", component: Landing },
    { path: "/components/:id", component: Landing },
  ]);
  await server.settle();
  return server;
}

describe("CreatePage's way back and its landing (#2465)", () => {
  afterEach(() => { clearToasts(); });

  it("names the place the operator came from, and goes there", async () => {
    await mount(`/systems/create?under=${west.id}`);
    const back = await screen.findByRole("button", { name: "← West" });
    expect(back).toHaveTextContent("West");
    expect(screen.queryByRole("button", { name: /Explore/ })).toBeNull();
    fireEvent.click(back);
    await waitFor(() => expect(landed).toBe(`/locations/${west.id}`));
  });

  it("says Explore when nothing says where the operator came from", async () => {
    await mount("/systems/create");
    expect(await screen.findByRole("button", { name: /Explore/ })).toBeInTheDocument();
  });

  it("lands a created row on its Overview, not in edit mode, with a created notice", async () => {
    await mount("/systems/create", admin, [], true, { "/systems": { id: uuidFor("sys-new"), name: "one-off", label: "One Off" } });
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "one-off" } });
    fireEvent.click(within(form).getByRole("button", { name: /create system/i }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-new")}`));
    expect(toasts().map((t) => t.title)).toEqual(["System created."]);
  });

  // A create that lands, or is refused, after the person went to another page
  // says so and moves nobody (#4180).
  for (const [how, status, title] of [["lands", 201, "System created."], ["is refused", 500, "The system was not created."]] as const) {
    it(`toasts and stays put when a create ${how} after the person left`, async () => {
      let answer!: () => void;
      const wait = new Promise<void>((r) => (answer = r));
      const server = await mount("/systems/create");
      server.set("POST /systems", async () => {
        await wait;
        return reply(status === 201 ? { id: uuidFor("sys-new") } : { status, detail: "boom" }, status);
      });
      const form = await screen.findByTestId("entity-create-form");
      fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "one-off" } });
      fireEvent.click(within(form).getByRole("button", { name: /create system/i }));
      await waitFor(() => expect(server.callsTo("POST", "/systems")).toHaveLength(1));
      window.history.pushState({}, "", `/locations/${west.id}`);
      window.dispatchEvent(new PopStateEvent("popstate"));
      await screen.findByTestId("landed");
      answer();
      await waitFor(() => expect(toasts().map((t) => t.title)).toEqual([title]));
      await server.settle();
      expect(window.location.pathname).toBe(`/locations/${west.id}`);
    });
  }
});

describe("CreatePage's ways in", () => {
  it("starts From scratch, the kind's own form", async () => {
    await mount("/systems/create");
    expect(await screen.findByRole("radio", { name: "From scratch" })).toBeChecked();
    expect(screen.getByTestId("entity-create-form")).toBeInTheDocument();
  });

  it("offers a location and a component no second way in: their templates retired (ADR-3287)", async () => {
    await mount("/locations/create");
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByTestId("create-mode")).toBeNull();
    cleanup();
    await mount("/components/create");
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByTestId("create-mode")).toBeNull();
  });

  it("has a Cancel that goes back (#2465)", async () => {
    await mount(`/systems/create?under=${west.id}`, admin, [mr55]);
    fireEvent.click(await screen.findByRole("radio", { name: "From a standard" }));
    fireEvent.change(await screen.findByLabelText("Standard"), { target: { value: "mr55" } });
    const cancel = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancel);
    await waitFor(() => expect(landed).toBe(`/locations/${west.id}`));
  });
});

describe("CreatePage's From a standard (#3289, #3291)", () => {
  afterEach(() => { clearToasts(); });

  const fromStandard = async () => {
    fireEvent.click(await screen.findByRole("radio", { name: "From a standard" }));
    const select = (await screen.findByLabelText("Standard")) as HTMLSelectElement;
    // The standards arrive a moment after the form is drawn; a choice made before has no option to land on.
    await waitFor(() => expect(select.options.length).toBeGreaterThan(1));
    return select;
  };

  // #3314: the Label field says what it will get, so a blank one is no surprise.
  it("shows the label the platform will give in the Label field's placeholder", async () => {
    const server = await mount(`/systems/create?under=${west.id}`, admin, [mr55]);
    server.set("POST /systems:renderLabel", () => ({ name: "board-1", ordinal: 1, label: "West", rule: "system" }));
    await fromStandard();
    const form = screen.getByTestId("create-from-standard");
    await pickTree(within(form).getByLabelText("System type"), "Board");
    await waitFor(() => expect((within(form).getByLabelText("Label") as HTMLInputElement).placeholder).toBe("West"));
    expect(server.callsTo("POST", "/systems:renderLabel").at(-1)?.body).toMatchObject({ system_type_id: "board", location: "hq.west" });
  });

  // The outposts list takes a fleet-wide grant (#4376).
  it("asks for no outpost list when the person has no fleet-wide outpost read", async () => {
    const server = await mount("/systems/create", { ...admin, permissions: [">"], fleet_permissions: [] }, [mr55]);
    // Choosing the standard draws the outpost picker: its pinned slot is staffed.
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    await screen.findByLabelText("Outpost");
    await server.settle();
    expect(server.callsTo("GET", "/outposts")).toEqual([]);
  });

  it("offers a system no template, only a standard", async () => {
    await mount("/systems/create", admin, [mr55]);
    expect(await screen.findByRole("radio", { name: "From a standard" })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: "From a template" })).toBeNull();
  });

  it("walks the standard's slots: a single pin comes chosen, a type-only slot offers its type's products, any slot may stay empty", async () => {
    const server = await mount(`/systems/create?under=${west.id}`, admin, [mr55], true, {
      "/systems": { id: uuidFor("sys-b"), name: "room-b", standard: "mr55", components: [{ component: "display-1", component_id: uuidFor("c-d1"), slot: "main-display", product: "boreal-edge-55", attached: true }, { component: "bar-1", component_id: uuidFor("c-b1"), slot: "video-bar", product: "kestrel-vroom-x", attached: false }], empty_slots: [] },
    });
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    const display = within(walk).getByLabelText("Product for Main Display") as HTMLSelectElement;
    const bar = within(walk).getByLabelText("Product for Video Bar") as HTMLSelectElement;
    // The single pin is chosen and offered alone; the type-only slot offers every video bar and starts empty.
    expect(display.value).toBe("boreal-edge-55");
    expect(Array.from(display.options).map((o) => o.value)).toEqual(["", "boreal-edge-55"]);
    expect(bar.value).toBe("");
    expect(Array.from(bar.options).map((o) => o.value)).toEqual(["", "kestrel-vroom", "kestrel-vroom-x"]);
    fireEvent.change(bar, { target: { value: "kestrel-vroom-x" } });
    const form = screen.getByTestId("create-from-standard");
    // Each address names its product as the slot select does, by label, never its slug.
    expect(within(form).queryByText("boreal-edge-55")).toBeNull();
    expect(within(form).queryByText("kestrel-vroom-x")).toBeNull();
    expect(within(form).getAllByText("Kestrel VRoom X").length).toBeGreaterThan(1);
    expect(treeValue(within(form).getByLabelText("Location"))).toBe("West");
    fireEvent.input(within(form).getByLabelText("Name"), { target: { value: "room-b" } });
    // An address with no outpost is refused before submit.
    fireEvent.input(within(form).getAllByPlaceholderText("unattached")[0], { target: { value: "10.0.0.5" } });
    expect(await within(form).findByText("An address needs an outpost to place its endpoint on.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create system" })).toBeDisabled();
    await server.settle();
    fireEvent.change(within(form).getByLabelText("Outpost"), { target: { value: "lab-outpost" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-b")}`));
    expect(server.callsTo("POST", "/systems").map((c) => c.body)).toEqual([
      { standard_id: "mr55", location: "hq.west", name: "room-b", outpost: "lab-outpost", slots: { "main-display": { product: "boreal-edge-55", attach: [{ host: "10.0.0.5" }] }, "video-bar": { product: "kestrel-vroom-x" } } },
    ]);
    expect(toasts().map((t) => t.title)).toEqual(["System created with 2 components."]);
  });

  it("posts no product for a slot the operator leaves empty, even a pinned one", async () => {
    // The plain create answers no components and no empty_slots: nothing was given slots.
    const server = await mount("/systems/create", admin, [mr55], true, { "/systems": { id: uuidFor("sys-c"), name: "room-c", standard: "mr55" } });
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    // A slot that holds systems takes no product; it stays empty until a child fills it.
    expect(within(walk).queryByLabelText("Product for Halves")).toBeNull();
    fireEvent.change(within(walk).getByLabelText("Product for Main Display"), { target: { value: "" } });
    fireEvent.input(within(screen.getByTestId("create-from-standard")).getByLabelText("Name"), { target: { value: "room-c" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-c")}`));
    expect(server.callsTo("POST", "/systems")[0]?.body).toEqual({ standard_id: "mr55", name: "room-c" });
    expect(toasts().map((t) => t.title)).toEqual(["System created. 3 slots are still empty."]);
  });

  it("lets deploy create without attaching: no address fields, nothing missing", async () => {
    await mount("/systems/create", deploy, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const form = await screen.findByTestId("create-from-standard");
    await screen.findByTestId("standard-create-slots");
    expect(within(form).queryAllByPlaceholderText("unattached")).toHaveLength(0);
    expect(within(form).getByPlaceholderText(/attaching needs endpoint:create/)).toBeDisabled();
    expect(within(form).queryByTestId("start-missing")).toBeNull();
  });

  it("refuses submit while the caller lacks what the create writes, naming it", async () => {
    await mount("/systems/create", { ...admin, permissions: ["*:read", "system:create"] }, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    expect(await screen.findByTestId("start-missing")).toHaveTextContent("Starting this as filled in needs component:create.");
    expect(screen.getByRole("button", { name: "Create system" })).toBeDisabled();
    // With every slot left empty it is the plain create, which system:create alone admits.
    fireEvent.change(within(screen.getByTestId("standard-create-slots")).getByLabelText("Product for Main Display"), { target: { value: "" } });
    await waitFor(() => expect(screen.queryByTestId("start-missing")).toBeNull());
  });

  it("names component:read too, for a caller who holds nothing on components", async () => {
    await mount("/systems/create", { ...admin, permissions: ["standard:read", "product:read", "component_type:read", "location:read", "outpost:read", "system:create"] }, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    expect(await screen.findByTestId("start-missing")).toHaveTextContent("component:create, component:read");
    expect(screen.getByRole("button", { name: "Create system" })).toBeDisabled();
  });

  it("reads products and component types only when the caller may, and still creates the system with its slots empty without them", async () => {
    const server = await mount("/systems/create", { ...admin, permissions: ["standard:read", "system:read", "location:read", "outpost:read", "system:create"] }, [mr55], false, { "/systems": { id: uuidFor("sys-d"), name: "room-d", standard: "mr55" } });
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    expect(within(walk).getByText("Picking products needs product:read and component_type:read.")).toBeInTheDocument();
    expect(Array.from((within(walk).getByLabelText("Product for Main Display") as HTMLSelectElement).options).map((o) => o.value)).toEqual([""]);
    expect(screen.queryByTestId("start-missing")).toBeNull();
    expect(server.calls.map((c) => c.path).filter((u) => /^\/(products|component-types)$/.test(u))).toEqual([]);
    fireEvent.input(within(screen.getByTestId("create-from-standard")).getByLabelText("Name"), { target: { value: "room-d" } });
    const create = screen.getByRole("button", { name: "Create system" });
    await waitFor(() => expect(create).toBeEnabled());
    fireEvent.click(create);
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-d")}`));
    expect(server.callsTo("POST", "/systems")[0]?.body).toEqual({ standard_id: "mr55", name: "room-d" });
  });
});

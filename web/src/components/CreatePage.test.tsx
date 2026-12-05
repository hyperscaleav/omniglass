import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import CreatePage from "./CreatePage";
import { TEMPLATES_KEY, type Template } from "../lib/templates";
import { ME_KEY, type Me } from "../lib/auth";
import { LOCATIONS_KEY, type Location } from "../lib/locations";
import { LOCATION_TYPES_KEY } from "../lib/location_types";
import { SYSTEMS_KEY } from "../lib/systems";
import { SYSTEM_TYPES_KEY } from "../lib/system_types";
import { COMPONENTS_KEY } from "../lib/components";
import { OUTPOSTS_KEY } from "../lib/outposts";
import { STANDARDS_KEY, type Standard } from "../lib/standards";
import { PRODUCTS_KEY } from "../lib/products";
import { COMPONENT_TYPES_KEY } from "../lib/component_types";
import { DRIVERS_KEY } from "../lib/drivers";
import { SECRETS_KEY } from "../lib/secrets";
import { TAGS_KEY } from "../lib/tags";
import { standardSlotsKey } from "../lib/system_slots";
import { uuidFor } from "../lib/testids";
import { toasts, clearToasts } from "../lib/toast";
import { treeValue } from "../components/TreeSelect.testkit";

// The fleet create page's two ways in (#1329): from scratch (the default, the
// kind's own form) or from a template of the kind, inside the page rather than a
// trip to the Templates catalog. The template face lists only the kind's
// templates (a location template for a location), shows what the chosen one
// creates, asks only what it needs, posts the kind's :createFromTemplate, and
// lands on the created row's id with the notice. ?under= is the default location.
// A system's second way in is from a standard (ADR-3287): the slots it pins to
// one product get that component, posted as POST /systems:createFromStandard.

const catalog: Template[] = [
  { kind: "standard_template", name: "mr55", label: "Meeting Room 55", standard: { slots: [{ name: "main-display", label: "Main display", quorum: 1 }] } },
  { kind: "location_template", name: "meeting-floor", label: "A floor of meeting rooms", location: { type: "floor", label: "Meeting floor" } },
  { kind: "component_template", name: "boreal-edge-55", label: "Boreal Edge 55 display", component: { product: "boreal-edge-55", inputs: { port: "161" } } },
];

const hq: Location = { id: uuidFor("l-hq"), name: "hq", label: "HQ", location_type: "campus", path: "hq" };
const west: Location = { id: uuidFor("l-west"), name: "west", label: "West", location_type: "building", parent_id: hq.id, path: "hq.west" };
const mr55: Standard = { id: uuidFor("std-mr55"), name: "mr55", label: "Meeting Room 55", namespace: "local", official: false };

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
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

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

// Records every write; any read the caches do not answer gets an empty body.
function api(answers: Record<string, unknown>) {
  const posts: { url: string; body: unknown }[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    if (req.method === "POST") {
      const body = JSON.parse((await req.clone().text()) || "null");
      posts.push({ url: req.url, body });
      for (const [suffix, answer] of Object.entries(answers)) if (req.url.endsWith(suffix)) return json(answer, 201);
      return json({});
    }
    return json({});
  });
  return posts;
}

function mount(path: string, me: Me = admin, standards: Standard[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...TEMPLATES_KEY], catalog);
  qc.setQueryData([...ME_KEY], me);
  qc.setQueryData([...LOCATIONS_KEY], [hq, west]);
  qc.setQueryData([...LOCATION_TYPES_KEY], []);
  qc.setQueryData([...SYSTEMS_KEY], []);
  qc.setQueryData([...SYSTEM_TYPES_KEY], []);
  qc.setQueryData([...COMPONENTS_KEY], []);
  qc.setQueryData([...OUTPOSTS_KEY], [{ name: "lab-outpost", enrolled: true, tags: {} }]);
  qc.setQueryData([...STANDARDS_KEY], standards);
  qc.setQueryData([...standardSlotsKey(mr55.id)], [
    { id: uuidFor("slot-md"), owner_kind: "standard", name: "main-display", label: "Main Display", quorum: 1, accepted_types: ["display"], pinned_products: ["boreal-edge-55"], position_labels: [], impact: "outage" },
    { id: uuidFor("slot-vb"), owner_kind: "standard", name: "video-bar", label: "Video Bar", quorum: 1, accepted_types: ["video-bar"], pinned_products: [], position_labels: [], impact: "degraded" },
  ]);
  qc.setQueryData([...PRODUCTS_KEY], [
    { id: uuidFor("p-e55"), name: "boreal-edge-55", label: "Boreal Edge 55", component_type: "display", component_type_id: uuidFor("t-d"), kind: "device", namespace: "local", official: false },
    { id: uuidFor("p-kv"), name: "kestrel-vroom", label: "Kestrel VRoom", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
    { id: uuidFor("p-kx"), name: "kestrel-vroom-x", label: "Kestrel VRoom X", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
  ]);
  qc.setQueryData([...COMPONENT_TYPES_KEY], [{ id: uuidFor("t-d"), name: "display", label: "Display" }, { id: uuidFor("t-vb"), name: "video-bar", label: "Video Bar" }]);
  qc.setQueryData([...DRIVERS_KEY], []);
  qc.setQueryData([...SECRETS_KEY], []);
  qc.setQueryData([...TAGS_KEY], []);
  window.history.pushState({}, "", path);
  landed = "";
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="/systems/create" component={() => <CreatePage kind="system" />} />
        <Route path="/locations/create" component={() => <CreatePage kind="location" />} />
        <Route path="/components/create" component={() => <CreatePage kind="component" />} />
        <Route path="/systems/:id" component={Landing} />
        <Route path="/locations/:id" component={Landing} />
        <Route path="/components/:id" component={Landing} />
      </Router>
    </QueryClientProvider>
  ));
}

const fromTemplate = async () => {
  fireEvent.click(await screen.findByRole("radio", { name: "From a template" }));
  return (await screen.findByLabelText("Template")) as HTMLSelectElement;
};
const offered = (picker: HTMLSelectElement) => Array.from(picker.options).map((o) => o.value).filter(Boolean);

describe("CreatePage's way back and its landing (#2465)", () => {
  afterEach(() => { vi.restoreAllMocks(); clearToasts(); });

  it("names the place the operator came from, and goes there", async () => {
    api({});
    mount(`/systems/create?under=${west.id}`);
    const back = await screen.findByRole("button", { name: "← West" });
    expect(back).toHaveTextContent("West");
    expect(screen.queryByRole("button", { name: /Explore/ })).toBeNull();
    fireEvent.click(back);
    await waitFor(() => expect(landed).toBe(`/locations/${west.id}`));
  });

  it("says Explore when nothing says where the operator came from", async () => {
    api({});
    mount("/systems/create");
    expect(await screen.findByRole("button", { name: /Explore/ })).toBeInTheDocument();
  });

  it("lands a created row on its Overview, not in edit mode, with a created notice", async () => {
    api({ "/systems": { id: uuidFor("sys-new"), name: "one-off", label: "One Off" } });
    mount("/systems/create");
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.input(within(form).getByPlaceholderText("exec-boardroom"), { target: { value: "one-off" } });
    fireEvent.click(within(form).getByRole("button", { name: /create system/i }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-new")}`));
    expect(toasts().map((t) => t.title)).toEqual(["System created."]);
  });
});

describe("CreatePage's From a template", () => {
  afterEach(() => vi.restoreAllMocks());

  it("starts From scratch, the kind's own form", async () => {
    api({});
    mount("/systems/create");
    expect(await screen.findByRole("radio", { name: "From scratch" })).toBeChecked();
    expect(screen.getByTestId("entity-create-form")).toBeInTheDocument();
    expect(screen.queryByTestId("template-create")).toBeNull();
  });

  it("creates locations from a location template under the carried parent", async () => {
    const posts = api({ "/locations:createFromTemplate": { template: "meeting-floor", locations: [{ location: "level-9", location_id: uuidFor("l-9"), type: "floor" }], systems: [], standards_created: [], to_attach: [] } });
    mount(`/locations/create?under=${west.id}`);
    const picker = await fromTemplate();
    expect(offered(picker)).toEqual(["meeting-floor"]);
    fireEvent.change(picker, { target: { value: "meeting-floor" } });
    const form = await screen.findByTestId("start-form-location");
    fireEvent.input(within(form).getByLabelText("Name"), { target: { value: "level-9" } });
    fireEvent.click(screen.getByRole("button", { name: "Start locations" }));
    await waitFor(() => expect(landed).toBe(`/locations/${uuidFor("l-9")}?from=meeting-floor`));
    expect(posts.find((p) => p.url.includes("FromTemplate"))).toEqual({ url: expect.stringMatching(/\/locations:createFromTemplate$/), body: { template: "meeting-floor", parent: "hq.west", name: "level-9" } });
  });

  it("has a Cancel that goes back (#2465)", async () => {
    api({});
    mount(`/components/create?under=${west.id}`);
    fireEvent.change(await fromTemplate(), { target: { value: "boreal-edge-55" } });
    const cancel = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancel);
    await waitFor(() => expect(landed).toBe(`/locations/${west.id}`));
  });

  it("creates a component from a template with its address", async () => {
    const posts = api({ "/components:createFromTemplate": { template: "boreal-edge-55", component: "display-1", component_id: uuidFor("c-1"), product: "boreal-edge-55", attached: true } });
    mount(`/components/create?under=${hq.id}`);
    const picker = await fromTemplate();
    expect(offered(picker)).toEqual(["boreal-edge-55"]);
    fireEvent.change(picker, { target: { value: "boreal-edge-55" } });
    const form = await screen.findByTestId("start-form-component");
    fireEvent.change(within(form).getByLabelText("Outpost"), { target: { value: "lab-outpost" } });
    fireEvent.input(within(form).getByLabelText("Address"), { target: { value: "10.0.0.20" } });
    fireEvent.click(screen.getByRole("button", { name: "Start component" }));
    await waitFor(() => expect(landed).toBe(`/components/${uuidFor("c-1")}?from=boreal-edge-55`));
    expect(posts.find((p) => p.url.includes("FromTemplate"))?.body).toEqual({ template: "boreal-edge-55", location: "hq", outpost: "lab-outpost", inputs: { host: "10.0.0.20" } });
  });

  it("hides the template choice from a caller who may not read templates", async () => {
    api({});
    mount("/components/create", { ...admin, permissions: ["component:read", "component:create", "location:read"] });
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByRole("radio", { name: "From a template" })).toBeNull();
  });
});

describe("CreatePage's From a standard (#3289, #3291)", () => {
  afterEach(() => { vi.restoreAllMocks(); clearToasts(); });

  const fromStandard = async () => {
    fireEvent.click(await screen.findByRole("radio", { name: "From a standard" }));
    return (await screen.findByLabelText("Standard")) as HTMLSelectElement;
  };

  it("offers a system no template, only a standard", async () => {
    api({});
    mount("/systems/create", admin, [mr55]);
    expect(await screen.findByRole("radio", { name: "From a standard" })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: "From a template" })).toBeNull();
  });

  it("walks the standard's slots: a single pin comes chosen, a type-only slot offers its type's products, any slot may stay empty", async () => {
    const posts = api({ "/systems:createFromStandard": { system: "room-b", system_id: uuidFor("sys-b"), standard: "mr55", standards_created: [], components: [{ component: "display-1", component_id: uuidFor("c-d1"), slot: "main-display", product: "boreal-edge-55", attached: true }, { component: "bar-1", component_id: uuidFor("c-b1"), slot: "video-bar", product: "kestrel-vroom-x", attached: false }], to_attach: ["bar-1"], empty_slots: [] } });
    mount(`/systems/create?under=${west.id}`, admin, [mr55]);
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
    expect(treeValue(within(form).getByLabelText("Location"))).toBe("West");
    fireEvent.input(within(form).getByLabelText("Name"), { target: { value: "room-b" } });
    // An address with no outpost is refused before submit.
    fireEvent.input(within(form).getAllByPlaceholderText("unattached")[0], { target: { value: "10.0.0.5" } });
    expect(await within(form).findByText("An address needs an outpost to place its endpoint on.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create system" })).toBeDisabled();
    fireEvent.change(within(form).getByLabelText("Outpost"), { target: { value: "lab-outpost" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-b")}`));
    expect(posts.filter((p) => p.url.includes("FromStandard"))).toEqual([{
      url: expect.stringMatching(/\/systems:createFromStandard$/),
      body: { standard: "mr55", location: "hq.west", name: "room-b", outpost: "lab-outpost", slots: { "main-display": { product: "boreal-edge-55", attach: [{ host: "10.0.0.5" }] }, "video-bar": { product: "kestrel-vroom-x" } } },
    }]);
    expect(toasts().map((t) => t.title)).toEqual(["System created with 2 components."]);
  });

  it("posts no product for a slot the operator leaves empty, even a pinned one", async () => {
    const posts = api({ "/systems:createFromStandard": { system: "room-c", system_id: uuidFor("sys-c"), standard: "mr55", standards_created: [], components: [], to_attach: [], empty_slots: ["main-display", "video-bar"] } });
    mount("/systems/create", admin, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    fireEvent.change(within(walk).getByLabelText("Product for Main Display"), { target: { value: "" } });
    fireEvent.input(within(screen.getByTestId("create-from-standard")).getByLabelText("Name"), { target: { value: "room-c" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-c")}`));
    expect(posts.find((p) => p.url.includes("FromStandard"))?.body).toEqual({ standard: "mr55", name: "room-c" });
    expect(toasts().map((t) => t.title)).toEqual(["System created. 2 slots have no component yet."]);
  });

  it("lets deploy create without attaching: no address fields, nothing missing", async () => {
    api({});
    mount("/systems/create", deploy, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const form = await screen.findByTestId("create-from-standard");
    await screen.findByTestId("standard-create-slots");
    expect(within(form).queryAllByPlaceholderText("unattached")).toHaveLength(0);
    expect(within(form).getByPlaceholderText(/attaching needs endpoint:create/)).toBeDisabled();
    expect(within(form).queryByTestId("start-missing")).toBeNull();
  });

  it("refuses submit while the caller lacks what the create writes, naming it", async () => {
    api({});
    mount("/systems/create", { ...admin, permissions: ["*:read", "system:create", "system:update"] }, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    expect(await screen.findByTestId("start-missing")).toHaveTextContent("component:create, component:update");
    expect(screen.getByRole("button", { name: "Create system" })).toBeDisabled();
  });
});

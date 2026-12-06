import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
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

function mount(path: string, me: Me = admin, standards: Standard[] = [], catalogue = true) {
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
  if (catalogue) qc.setQueryData([...PRODUCTS_KEY], [
    { id: uuidFor("p-e55"), name: "boreal-edge-55", label: "Boreal Edge 55", component_type: "display", component_type_id: uuidFor("t-d"), kind: "device", namespace: "local", official: false },
    { id: uuidFor("p-kv"), name: "kestrel-vroom", label: "Kestrel VRoom", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
    { id: uuidFor("p-kx"), name: "kestrel-vroom-x", label: "Kestrel VRoom X", component_type: "video-bar", component_type_id: uuidFor("t-vb"), kind: "device", namespace: "local", official: false },
  ]);
  if (catalogue) qc.setQueryData([...COMPONENT_TYPES_KEY], [{ id: uuidFor("t-d"), name: "display", label: "Display" }, { id: uuidFor("t-vb"), name: "video-bar", label: "Video Bar" }]);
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

describe("CreatePage's ways in", () => {
  afterEach(() => vi.restoreAllMocks());

  it("starts From scratch, the kind's own form", async () => {
    api({});
    mount("/systems/create");
    expect(await screen.findByRole("radio", { name: "From scratch" })).toBeChecked();
    expect(screen.getByTestId("entity-create-form")).toBeInTheDocument();
  });

  it("offers a location and a component no second way in: their templates retired (ADR-3287)", async () => {
    api({});
    mount("/locations/create");
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByTestId("create-mode")).toBeNull();
    cleanup();
    mount("/components/create");
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByTestId("create-mode")).toBeNull();
  });

  it("has a Cancel that goes back (#2465)", async () => {
    api({});
    mount(`/systems/create?under=${west.id}`, admin, [mr55]);
    fireEvent.click(await screen.findByRole("radio", { name: "From a standard" }));
    fireEvent.change(await screen.findByLabelText("Standard"), { target: { value: "mr55" } });
    const cancel = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancel);
    await waitFor(() => expect(landed).toBe(`/locations/${west.id}`));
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
    const posts = api({ "/systems": { id: uuidFor("sys-b"), name: "room-b", standard: "mr55", components: [{ component: "display-1", component_id: uuidFor("c-d1"), slot: "main-display", product: "boreal-edge-55", attached: true }, { component: "bar-1", component_id: uuidFor("c-b1"), slot: "video-bar", product: "kestrel-vroom-x", attached: false }], empty_slots: [] } });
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
    fireEvent.change(within(form).getByLabelText("Outpost"), { target: { value: "lab-outpost" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-b")}`));
    expect(posts.filter((p) => /\/systems$/.test(p.url))).toEqual([{
      url: expect.stringMatching(/\/systems$/),
      body: { standard_id: "mr55", location: "hq.west", name: "room-b", outpost: "lab-outpost", slots: { "main-display": { product: "boreal-edge-55", attach: [{ host: "10.0.0.5" }] }, "video-bar": { product: "kestrel-vroom-x" } } },
    }]);
    expect(toasts().map((t) => t.title)).toEqual(["System created with 2 components."]);
  });

  it("posts no product for a slot the operator leaves empty, even a pinned one", async () => {
    // The plain create answers no components and no empty_slots: nothing was given slots.
    const posts = api({ "/systems": { id: uuidFor("sys-c"), name: "room-c", standard: "mr55" } });
    mount("/systems/create", admin, [mr55]);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    fireEvent.change(within(walk).getByLabelText("Product for Main Display"), { target: { value: "" } });
    fireEvent.input(within(screen.getByTestId("create-from-standard")).getByLabelText("Name"), { target: { value: "room-c" } });
    fireEvent.click(screen.getByRole("button", { name: "Create system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-c")}`));
    expect(posts.find((p) => /\/systems$/.test(p.url))?.body).toEqual({ standard_id: "mr55", name: "room-c" });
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
    // With every slot left empty it is the plain create, which system:create alone admits.
    fireEvent.change(within(screen.getByTestId("standard-create-slots")).getByLabelText("Product for Main Display"), { target: { value: "" } });
    await waitFor(() => expect(screen.queryByTestId("start-missing")).toBeNull());
  });

  it("reads products and component types only when the caller may, and still creates the system with its slots empty without them", async () => {
    const posts = api({ "/systems": { id: uuidFor("sys-d"), name: "room-d", standard: "mr55" } });
    const fetched = vi.mocked(globalThis.fetch);
    mount("/systems/create", { ...admin, permissions: ["standard:read", "system:read", "location:read", "outpost:read", "system:create"] }, [mr55], false);
    fireEvent.change(await fromStandard(), { target: { value: "mr55" } });
    const walk = await screen.findByTestId("standard-create-slots");
    expect(within(walk).getByText("Picking products needs product:read and component_type:read.")).toBeInTheDocument();
    expect(Array.from((within(walk).getByLabelText("Product for Main Display") as HTMLSelectElement).options).map((o) => o.value)).toEqual([""]);
    expect(screen.queryByTestId("start-missing")).toBeNull();
    const urls = fetched.mock.calls.map(([req]) => (req as Request).url);
    expect(urls.filter((u) => /\/(products|component-types)(\?|$)/.test(u))).toEqual([]);
    fireEvent.input(within(screen.getByTestId("create-from-standard")).getByLabelText("Name"), { target: { value: "room-d" } });
    const create = screen.getByRole("button", { name: "Create system" });
    await waitFor(() => expect(create).toBeEnabled());
    fireEvent.click(create);
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-d")}`));
    expect(posts.find((p) => /\/systems$/.test(p.url))?.body).toEqual({ standard_id: "mr55", name: "room-d" });
  });
});

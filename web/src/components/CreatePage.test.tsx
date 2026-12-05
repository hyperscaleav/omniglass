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
import { DRIVERS_KEY } from "../lib/drivers";
import { SECRETS_KEY } from "../lib/secrets";
import { TAGS_KEY } from "../lib/tags";
import { uuidFor } from "../lib/testids";
import { toasts, clearToasts } from "../lib/toast";
import { treeValue } from "../components/TreeSelect.testkit";

// The fleet create page's two ways in (#1329): from scratch (the default, the
// kind's own form) or from a template of the kind, inside the page rather than a
// trip to the Templates catalog. The template face lists only the kind's
// templates (a location template for a location), shows what the chosen one
// creates, asks only what it needs, posts the kind's :createFromTemplate, and
// lands on the created row's id with the notice. ?under= is the default location.

const catalog: Template[] = [
  { kind: "standard_template", name: "mr55", label: "Meeting Room 55", standard: { slots: [{ name: "main-display", label: "Main display", quorum: 1 }] } },
  { kind: "system_template", name: "staffed-room-system", label: "Meeting Room 55, staffed", system: { standard: "mr55", slots: { "main-display": { component: "boreal-edge-55" } } } },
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
  qc.setQueryData([...PRODUCTS_KEY], []);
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

  it("creates a system from a template at the carried location and lands on its id", async () => {
    const posts = api({ "/systems:createFromTemplate": { template: "staffed-room-system", system: "meeting-1", system_id: uuidFor("sys-1"), standard: "mr55", standards_created: [], components: [], to_attach: [] } });
    mount(`/systems/create?under=${west.id}`, admin, [mr55]);
    const picker = await fromTemplate();
    expect(offered(picker)).toEqual(["staffed-room-system"]);
    expect(screen.queryByTestId("entity-create-form")).toBeNull();
    fireEvent.change(picker, { target: { value: "staffed-room-system" } });
    const form = await screen.findByTestId("start-form-system");
    expect(treeValue(within(form).getByLabelText("Location"))).toBe("West");
    fireEvent.click(screen.getByRole("button", { name: "Start system" }));
    await waitFor(() => expect(landed).toBe(`/systems/${uuidFor("sys-1")}?from=staffed-room-system`));
    // The unclassified scratch form asks no name preview (#1548) and the template face mounts
    // none, so the one write is the create.
    expect(posts.filter((p) => p.url.includes(":renderLabel"))).toEqual([]);
    expect(posts.filter((p) => p.url.includes("FromTemplate"))).toEqual([{ url: expect.stringMatching(/\/systems:createFromTemplate$/), body: { template: "staffed-room-system", location: "hq.west" } }]);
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

  it("has a Cancel that goes back, and says why the other standards are not offered (#2465)", async () => {
    api({});
    mount(`/systems/create?under=${west.id}`, admin, [mr55, { id: uuidFor("std-other"), name: "huddle", label: "Huddle", namespace: "local", official: false }]);
    await fromTemplate();
    expect(screen.getByTestId("template-scope")).toHaveTextContent(/1 of the 2 standards/);
    expect(screen.getByTestId("template-scope")).toHaveTextContent(/has no system template/i);
    fireEvent.change(screen.getByLabelText("Template"), { target: { value: "staffed-room-system" } });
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

  it("refuses submit while the caller lacks what the start writes, naming it", async () => {
    api({});
    // mr55 is not held: the start would create it from its template, which deploy may not.
    mount("/systems/create", deploy);
    fireEvent.change(await fromTemplate(), { target: { value: "staffed-room-system" } });
    expect(await screen.findByTestId("start-missing")).toHaveTextContent("standard:create");
    expect(screen.getByRole("button", { name: "Start system" })).toBeDisabled();
  });

  it("hides the template choice from a caller who may not read templates", async () => {
    api({});
    mount("/systems/create", { ...admin, permissions: ["system:read", "system:create", "location:read"] });
    await screen.findByTestId("entity-create-form");
    expect(screen.queryByRole("radio", { name: "From a template" })).toBeNull();
  });
});

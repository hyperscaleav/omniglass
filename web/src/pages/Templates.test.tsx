import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Templates from "./Templates";
import { TEMPLATES_KEY, type Template } from "../lib/templates";
import { ME_KEY, type Me } from "../lib/auth";
import { LOCATIONS_KEY, type Location } from "../lib/locations";
import { OUTPOSTS_KEY } from "../lib/outposts";
import { STANDARDS_KEY, type Standard } from "../lib/standards";
import { PRODUCTS_KEY } from "../lib/products";
import { DRIVERS_KEY } from "../lib/drivers";
import { SECRETS_KEY } from "../lib/secrets";
import { uuidFor } from "../lib/testids";
import { standardSlotsKey } from "../lib/system_slots";

// The Templates page (#1329): the catalog of standard templates, the one kind
// (ADR-3287), each row a blade that renders what the template creates from
// its own body, and "Start from this template" (gated by standard:create)
// opening the standard form, whose submit posts its route and lands on the
// created row with ?from=. Data is seeded into the query cache.

const catalog: Template[] = [
  {
    kind: "standard_template", name: "mr55", label: "Meeting Room 55", description: "A 55-inch meeting room.",
    standard: {
      parent: "meeting-room",
      slots: [
        { name: "video-bar", label: "Video bar", quorum: 1, capacity: 1, accepted_types: ["video-bar"] },
        { name: "main-display", label: "Main display", quorum: 1, capacity: 1, pinned_products: ["boreal-edge-55"] },
      ],
      choices: [{ name: "audio", label: "Audio", alternates: [{ name: "bar", label: "From the bar" }, { name: "dsp", label: "A DSP" }] }],
    },
  },
  { kind: "standard_template", name: "meeting-room", label: "Meeting Room", standard: { slots: [{ name: "video-bar", label: "Video bar", quorum: 1 }] } },
];

// Locations are offered and posted by dotted path; the create flows carry a uuid.
const hq: Location = { id: uuidFor("l-hq"), name: "hq", label: "HQ", location_type: "campus", path: "hq" };
const west: Location = { id: uuidFor("l-west"), name: "west", label: "West", location_type: "building", parent_id: hq.id, path: "hq.west" };
const standards: Standard[] = [{ id: uuidFor("std-mr"), name: "meeting-room", label: "Meeting room", namespace: "local", official: false }];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

let landed = "";
function Landing() {
  const loc = useLocation();
  landed = `${loc.pathname}${loc.search}`;
  return <div data-testid="landed" />;
}

// A deploy-shaped caller (the seeded deploy role over viewer's read floor):
// location, system and component create/update/rename/move, no standard:create,
// no endpoint:create.
const deploy: Me = {
  user: { id: "u-deploy", kind: "person" }, person: { username: "deploy" }, grants: [],
  permissions: ["*:read", ...["location", "system", "component"].flatMap((r) => ["create", "update", "rename", "move"].map((a) => `${r}:${a}`))],
};

function mount(path: string, me: Me = admin, held: Standard[] = standards, slots: Record<string, unknown[]> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...TEMPLATES_KEY], catalog);
  qc.setQueryData([...ME_KEY], me);
  qc.setQueryData([...LOCATIONS_KEY], [hq, west]);
  qc.setQueryData([...OUTPOSTS_KEY], [{ name: "lab-outpost", enrolled: true, tags: {} }]);
  qc.setQueryData([...STANDARDS_KEY], held);
  for (const [id, r] of Object.entries(slots)) qc.setQueryData([...standardSlotsKey(id)], r);
  qc.setQueryData([...PRODUCTS_KEY], []);
  qc.setQueryData([...DRIVERS_KEY], []);
  qc.setQueryData([...SECRETS_KEY], []);
  window.history.pushState({}, "", path);
  landed = "";
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="/templates" component={Templates} />
        <Route path="/systems/:id" component={Landing} />
        <Route path="/standards" component={Landing} />
        <Route path="/locations/:id" component={Landing} />
        <Route path="/components/:id" component={Landing} />
      </Router>
    </QueryClientProvider>
  ));
}

const blade = async (rowText: string): Promise<HTMLElement> => {
  fireEvent.click(await screen.findByText(rowText));
  return await waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
};

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

describe("Templates page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the standard templates, the one kind, and teaches what a template is on the rail", async () => {
    mount("/templates");
    expect(await screen.findByText("Meeting Room 55")).toBeInTheDocument();
    expect(screen.getByTestId("template-teach")).toHaveTextContent("An example you clone, then own");
    // A variant names its parent by the parent template's label.
    expect(screen.getByText("2 slots, a variant of Meeting Room")).toBeInTheDocument();
  });

  it("renders a standard template's slots and choices from its body", async () => {
    mount("/templates");
    const b = await blade("Meeting Room 55");
    const preview = within(b).getByTestId("preview-standard");
    expect(within(preview).getByText("Video bar")).toBeInTheDocument();
    expect(within(preview).getByText("boreal-edge-55")).toBeInTheDocument();
    expect(within(preview).getByText("From the bar (default)")).toBeInTheDocument();
    expect(within(b).getByText("A 55-inch meeting room.")).toBeInTheDocument();
    // The blade's Variant of names the parent by label too, not its slug.
    expect(within(b).getByText("Meeting Room")).toBeInTheDocument();
    expect(within(b).queryByText("meeting-room")).toBeNull();
  });

  it("offers Start only to a caller who may create a standard", async () => {
    mount("/templates", viewer);
    const b = await blade("Meeting Room 55");
    expect(within(b).queryByRole("button", { name: /start from this template/i })).toBeNull();
    expect(within(b).getByTestId("start-needs")).toHaveTextContent("needs standard:create");
  });

  it("shows the API's refusal and lands nowhere", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      json({ title: "Unprocessable Entity", status: 422, detail: "mr55 is a variant of meeting-room: create a standard from meeting-room first, or name the standard it hangs off as parent" }, 422),
    );
    mount("/templates");
    const b = await blade("Meeting Room 55");
    fireEvent.click(within(b).getByRole("button", { name: /start from this template/i }));
    const form = await screen.findByTestId("start-form-standard");
    expect(within(form).getByLabelText("Variant of")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /create standard/i }));
    expect(await within(form).findByRole("alert")).toHaveTextContent("create a standard from meeting-room first");
    expect(landed).toBe("");
  });

  it("creates a standard from its template and lands on its blade with ?from=", async () => {
    let sent: unknown;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      sent = JSON.parse(await req.clone().text());
      return json({ id: uuidFor("std-east"), name: "mr55-east", label: "East", official: false }, 201);
    });
    mount("/templates");
    const b = await blade("Meeting Room 55");
    fireEvent.click(within(b).getByRole("button", { name: /start from this template/i }));
    const form = await screen.findByTestId("start-form-standard");
    fireEvent.input(within(form).getByPlaceholderText("mr55"), { target: { value: "mr55-east" } });
    fireEvent.click(screen.getByRole("button", { name: /create standard/i }));
    await waitFor(() => expect(landed).toBe("/standards?open=mr55-east&from=mr55"));
    expect(sent).toEqual({ template: "mr55", name: "mr55-east" });
  });

  it("refuses a standard deploy cannot create, naming the permission", async () => {
    mount("/templates", deploy);
    const b = await blade("Meeting Room 55");
    expect(within(b).getByTestId("start-needs")).toHaveTextContent("needs standard:create");
  });
});

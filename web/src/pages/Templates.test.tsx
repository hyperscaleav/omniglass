import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { fireEvent, screen, waitFor, within, renderRoutes } from "../testing/render";
import { useLocation } from "@solidjs/router";
import Templates from "./Templates";
import { type Template } from "../lib/templates";
import { type Me } from "../lib/auth";
import { type Location } from "../lib/locations";
import { type Standard } from "../lib/standards";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Req, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { tipOf } from "../test-tip";

// The Templates page (#1329): the catalog of standard templates, the one kind
// (ADR-3287), each row a blade that renders what the template creates from
// its own body, and "Start from this template" (gated by standard:create)
// opening the standard form, whose submit posts its route and lands on the
// created row with ?from=. A fake server answers the lists.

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

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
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
  user: { id: "u-deploy", kind: "person" }, person: { username: "deploy" }, grants: [], fleet_permissions: ["*:read"],
  permissions: ["*:read", ...["location", "system", "component"].flatMap((r) => ["create", "update", "rename", "move"].map((a) => `${r}:${a}`))],
};

async function mount(path: string, me: Me = admin, held: Standard[] = standards, slots: Record<string, unknown[]> = {}, routes: Table = {}) {
  const server = serve({
    "/templates": { templates: catalog },
    "/auth/me": me,
    "/locations": { locations: [hq, west] },
    "/outposts": { outposts: [{ name: "lab-outpost", enrolled: true, effective_tags: {} }] },
    "/standards": { standards: held },
    "/standards/{namespace}/{id}/slots": (req: Req) => ({ slots: slots[req.params.id] ?? [] }),
    "/standards/{namespace}/{id}/connections": { connections: [] },
    "/products": { products: [] },
    "/drivers": { drivers: [] },
    "/secrets": { secrets: [] },
    ...routes,
  });
  window.history.pushState({}, "", path);
  landed = "";
  const r = renderRoutes([
    { path: "/templates", component: () => <SignedIn><Templates /></SignedIn> },
    { path: "/systems/:id", component: Landing },
    { path: "/standards", component: Landing },
    { path: "/locations/:id", component: Landing },
    { path: "/components/:id", component: Landing },
  ]);
  await server.settle();
  return Object.assign(r, { server });
}

// The blade reads the list on its own, so it shows "not found" for a moment
// before that read answers: wait for the answer before looking inside.
const blade = async (rowText: string): Promise<HTMLElement> => {
  fireEvent.click(await screen.findByText(rowText));
  const el = await waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await waitFor(() => {
    if (el.textContent?.includes("Template not found.")) throw new Error("blade has not read its template yet");
  });
  return el;
};

describe("Templates page", () => {
  it("lists the standard templates, the one kind, and teaches what a template is on the rail", async () => {
    await mount("/templates");
    expect(await screen.findByText("Meeting Room 55")).toBeInTheDocument();
    expect(screen.getByTestId("template-teach")).toHaveTextContent("An example you clone, then own");
    // A variant names its parent by the parent template's label.
    expect(screen.getByText("2 slots, a variant of Meeting Room")).toBeInTheDocument();
  });

  it("renders a standard template's slots and choices from its body", async () => {
    await mount("/templates");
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

  // A long type name used to run past the drawer's edge (#3920). jsdom cannot
  // measure it, so this holds the classes that let a chip wrap, and the tip.
  it("lets a slot's accepted type wrap, and names it in full on hover", async () => {
    await mount("/templates");
    const preview = within(await blade("Meeting Room 55")).getByTestId("preview-standard");
    const row = preview.querySelector('tr[data-slot="video-bar"]') as HTMLElement;
    const chip = within(row).getByText("video-bar", { selector: ".badge" });
    expect(chip.classList.contains("whitespace-nowrap")).toBe(false);
    expect(chip.classList.contains("h-auto")).toBe(true);
    expect(await tipOf(chip)).toBe("video-bar");
  });

  it("offers Start only to a caller who may create a standard", async () => {
    await mount("/templates", viewer);
    const b = await blade("Meeting Room 55");
    expect(within(b).queryByRole("button", { name: /start from this template/i })).toBeNull();
    expect(within(b).getByTestId("start-needs")).toHaveTextContent("needs standard:create");
  });

  it("shows the API's refusal and lands nowhere", async () => {
    const { server } = await mount("/templates", admin, standards, {}, {
      "POST /standards:createFromTemplate": reply(
        { title: "Unprocessable Entity", status: 422, detail: "mr55 is a variant of meeting-room: create a standard from meeting-room first, or name the standard it hangs off as parent" },
        422,
      ),
    });
    const b = await blade("Meeting Room 55");
    fireEvent.click(within(b).getByRole("button", { name: /start from this template/i }));
    const form = await screen.findByTestId("start-form-standard");
    await server.settle();
    expect(within(form).getByLabelText("Variant of")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /create standard/i }));
    expect(await within(form).findByRole("alert")).toHaveTextContent("create a standard from meeting-room first");
    expect(landed).toBe("");
  });

  it("creates a standard from its template and lands on its blade with ?from=", async () => {
    const { server } = await mount("/templates", admin, standards, {}, {
      "POST /standards:createFromTemplate": reply({ id: uuidFor("std-east"), name: "mr55-east", label: "East", official: false }, 201),
    });
    const b = await blade("Meeting Room 55");
    fireEvent.click(within(b).getByRole("button", { name: /start from this template/i }));
    const form = await screen.findByTestId("start-form-standard");
    await server.settle();
    fireEvent.input(within(form).getByPlaceholderText("mr55"), { target: { value: "mr55-east" } });
    fireEvent.click(screen.getByRole("button", { name: /create standard/i }));
    await waitFor(() => expect(landed).toBe("/standards?open=mr55-east&from=mr55"));
    expect(server.callsTo("POST", "/standards:createFromTemplate")[0].body).toEqual({ template: "mr55", name: "mr55-east" });
  });

  it("refuses a standard deploy cannot create, naming the permission", async () => {
    await mount("/templates", deploy);
    const b = await blade("Meeting Room 55");
    expect(within(b).getByTestId("start-needs")).toHaveTextContent("needs standard:create");
  });
});

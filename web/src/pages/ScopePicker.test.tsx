import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { Show } from "solid-js";
import Users from "./Users";
import Groups from "./Groups";
import { useMe, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";

// The list of what a role covers (#4443), on a person and on a user group: a
// thing shows under the thing it is inside, so an admin can see what a grant
// covers before making it. parent is a name and parent_id an id, as the API
// sends them.
const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const alice = { id: uuidFor("u-alice"), kind: "person", active: true, person: { username: "alice" }, grants: [], groups: [] };
const group = { id: uuidFor("g-hd"), name: "help-desk", label: "Help Desk", member_count: 0, grant_count: 0 };
const viewer = { id: uuidFor("r-viewer"), name: "viewer", label: "Viewer", permissions: [] };

const row = (key: string, label: string, parent?: { key: string }, extra: object = {}) => ({
  id: uuidFor(key),
  name: key,
  label,
  ...(parent ? { parent: parent.key, parent_id: uuidFor(parent.key) } : {}),
  ...extra,
});

const locations = [
  row("east", "East", undefined, { location_type: "site" }),
  row("east-lab", "Lab", { key: "east" }, { location_type: "floor" }),
  row("west", "West", undefined, { location_type: "site" }),
  row("west-lab", "Lab", { key: "west" }, { location_type: "floor" }),
];
const systems = [
  row("hall", "Main hall"),
  row("hall-north", "North half", { key: "hall" }),
  // Its parent is not in the list: this reader may not open it.
  row("orphan", "Orphan system", { key: "hidden" }),
];
const components = [row("codec", "Codec"), row("camera", "Camera", { key: "codec" })];

function api() {
  return serve({
    "/auth/me": me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/users": { users: [alice] },
    "/users/{id}": alice,
    "/users/{id}/identity-links": { links: [] },
    "/users/{id}/sessions": { sessions: [] },
    "/user-groups": { groups: [group] },
    "/user-groups/{group}": group,
    "/user-groups/{group}/members": { members: [] },
    "/user-groups/{group}/grants": { grants: [] },
    "/user-groups/{group}/idp-mappings": { mappings: [] },
    "/roles": { roles: [viewer], permission_universe: [] },
    "/locations": { locations },
    "/location-types": { location_types: [] },
    "/systems": { systems },
    "/components": { components },
  });
}

afterEach(() => window.history.pushState({}, "", "/"));

const pages = [
  { name: "a person", page: Users, url: `/?u=${uuidFor("u-alice")}&edit=1` },
  { name: "a user group", page: Groups, url: `/?g=${uuidFor("g-hd")}&edit=1` },
];

describe.each(pages)("what a role covers, for $name (#4443)", ({ page: Page, url }) => {
  async function open(kind: "location" | "system" | "component") {
    window.history.pushState({}, "", url);
    const server = api();
    function Known() {
      const who = useMe();
      return <Show when={who.data}><Page /></Show>;
    }
    render(() => <Known />);
    await server.settle();
    const box = await waitFor(() => screen.getByRole("combobox", { name: "Add a grant" }));
    await server.settle();
    const type = (value: string) => fireEvent.input(box, { target: { value } });
    for (const v of ["viewer", kind]) {
      type(v);
      fireEvent.keyDown(box, { key: "Enter" });
    }
    fireEvent.focus(box);
    fireEvent.input(box, { target: { value: "x" } });
    type("");
    // A row under another one carries the tree mark.
    const rows = () => within(screen.getByRole("listbox")).getAllByRole("option").map((o) => `${o.classList.contains("tree-glyph") ? "> " : ""}${o.textContent}`);
    return { box, type, rows };
  }

  // The indent already says what an inner row is inside, so it says no more.
  it("shows an inner location under the outer one, and a search tells two of the same name apart", async () => {
    const { type, rows } = await open("location");
    expect(rows()).toEqual(["East", "> Lab", "West", "> Lab"]);
    type("lab");
    expect(rows()).toEqual(["LabEast", "LabWest"]);
  });

  it("shows an inner system under the outer one, and keeps one whose parent is not listed", async () => {
    const { rows } = await open("system");
    expect(rows()).toEqual(["Main hall", "> North half", "Orphan system"]);
  });

  it("shows an inner component under the outer one", async () => {
    const { rows } = await open("component");
    expect(rows()).toEqual(["Codec", "> Camera"]);
  });

  it("finds an inner row by its label or its name, and says what it is inside", async () => {
    const { type, rows } = await open("system");
    type("north");
    expect(rows()).toEqual(["North halfMain hall"]);
    type("hall-n");
    expect(rows()).toEqual(["North halfMain hall"]);
  });

  it("says which of two same-named things the grant was made on", async () => {
    const { box, type, rows } = await open("location");
    type("lab");
    expect(rows()).toEqual(["LabEast", "LabWest"]);
    fireEvent.keyDown(box, { key: "Enter" });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(screen.getByLabelText("Remove staged viewer @ ≥ location:East / Lab")).toBeTruthy();
  });
});

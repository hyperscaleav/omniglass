import { revalidate as refetch } from "@solidjs/router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within, flush } from "../testing/render";
import { revalidate } from "@solidjs/router";
import EntityForm, { EntityCreateForm } from "./EntityForm";
import { BladesContext, createBladeController, createEditSlot, type BladeEdit } from "../lib/blades";
import { checkSystemRename, createSystem } from "../lib/systems";
import { checkLocationRename } from "../lib/locations";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickTree, treeValue } from "./TreeSelect.testkit";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";
import { reply, serve, type Table, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// EntityForm (#826 slice 1): the ONE form per fleet kind. It renders read or
// edit against a slot its host owns (the workspace's Configure tab, the
// blade, the explorer's glance), so the fields and their gates are the same
// wherever the operator meets them. These tests drive it on a bare page host.

const calls: string[] = [];
// revalidate answers as it always did; the mock only records what it was asked to read again.
vi.mock("@solidjs/router", async (orig) => {
  const real = await orig<typeof import("@solidjs/router")>();
  return { ...real, revalidate: vi.fn(real.revalidate) };
});
const revalidated = () => vi.mocked(revalidate).mock.calls.flatMap(([k]) => (Array.isArray(k) ? k : k === undefined ? [] : [k]));
vi.mock("../lib/locations", async (orig) => {
  const real = await orig<typeof import("../lib/locations")>();
  return {
    ...real,
    updateLocation: vi.fn(async (id: string) => { calls.push(`update:${id}`); return {}; }),
    moveLocation: vi.fn(async (id: string, parent: string) => { calls.push(`move:${id}:${parent}`); return {}; }),
    renameLocation: vi.fn(async (id: string, name: string) => { calls.push(`rename:${id}:${name}`); return {}; }),
    checkLocationRename: vi.fn(),
  };
});

vi.mock("../lib/systems", async (orig) => {
  const real = await orig<typeof import("../lib/systems")>();
  return {
    ...real,
    checkSystemRename: vi.fn(),
    createSystem: vi.fn(async () => ({ id: "new-system-id" })),
  };
});

vi.mock("../lib/components", async (orig) => {
  const real = await orig<typeof import("../lib/components")>();
  return {
    ...real,
    checkComponentRename: vi.fn(),
  };
});

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const updaterOnly: Me = { user: { id: "u-up", kind: "person" }, person: { username: "up" }, permissions: ["system:read", "system:update", "location:read", "location:update", "tag:read"], grants: [] };

async function mount(kind: "system" | "location", id: string, me: Me = owner, systemActions: string[] = ["create", "update", "delete"]) {
  return await mountHost(kind, id, "page", me, systemActions);
}

// What the API answers for the panels a face carries beside its fields (tags
// set on it, its alarms, its reachability and the rest), none of them holding
// anything here.
const panels: Table = {
  "/components": { components: [] },
  "/endpoints": { endpoints: [] },
  "/outposts": { outposts: [] },
  ...SCHEDULE_ROUTES,
  "/severity-levels": { severity_levels: [] },
  "/components/{name}:listTags": { tags: [] },
  "/systems/{name}:listTags": { tags: [] },
  "/locations/{name}:listTags": { tags: [] },
  "/components/{name}/alarms": { alarms: [] },
  "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
  "/locations/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
  "/components/{name}/effective-secrets": { secrets: [] },
  "/components/{name}/effective-tags": { tags: [] },
  "/components/{name}/effective-variables": { variables: [] },
  "/components/{name}/properties": { properties: [] },
  "/components/{name}/reachability": { component: "mic", endpoints: [] },
  "/systems/{name}/health": { health: "healthy", transitions: [] },
};

// What the API answers a form on a system or a location: the row, the places and
// catalogs its pickers read, and nothing set on it yet.
function formApi(me: Me, systemActions: string[], over: Table = {}): Table {
  return {
    ...panels,
    "/auth/me": me,
    "/systems": {
      systems: [
        { id: uuidFor("ef-sys"), name: "huddle", label: "Huddle Room", standard: "huddle-room", system_type: "huddle", location: "huddle-room", location_id: uuidFor("ef-room"), actions: systemActions },
      ],
    },
    "/locations": {
      locations: [
        { id: uuidFor("ef-hq"), name: "hq", label: "Headquarters", location_type: "campus", parent_id: null, actions: ["create", "update", "delete"] },
        { id: uuidFor("ef-west"), name: "west", label: "West Building", location_type: "building", parent_id: uuidFor("ef-hq"), actions: ["create", "update", "delete"] },
        { id: uuidFor("ef-room"), name: "huddle-room", label: "Huddle Room", location_type: "room", parent_id: uuidFor("ef-west"), actions: ["create", "update", "delete"] },
      ],
    },
    "/location-types": {
      location_types: [
        { id: uuidFor("t-campus"), name: "campus", label: "Campus", allowed_parent_types: ["root"] },
        { id: uuidFor("t-building"), name: "building", label: "Building", allowed_parent_types: ["root", "campus"] },
        { id: uuidFor("t-room"), name: "room", label: "Room", allowed_parent_types: ["building", "campus"] },
      ],
    },
    "/standards": { standards: [{ id: uuidFor("std"), name: "huddle-room", label: "Huddle Room Standard" }] },
    "/system-types": { system_types: [{ id: uuidFor("st"), name: "huddle", label: "Huddle" }] },
    "/tags": { tags: [] },
    "/systems/{name}/slots": { slots: [] },
    "/systems/{name}/member-systems": { members: [] },
    "/systems/{name}/properties": { properties: [] },
    "/locations/{name}/properties": { properties: [] },
    ...over,
  };
}

async function mountHost(kind: "system" | "location", id: string, host: "page" | "blade", me: Me = owner, systemActions: string[] = ["create", "update", "delete"], over: Table = {}) {
  const server = serve(formApi(me, systemActions, over));
  window.history.pushState({}, "", "/x");
  let slot!: BladeEdit;
  render(() => {
            const blades = createBladeController();
            slot = createEditSlot();
            return (
              <BladesContext value={blades}>
                <SignedIn><EntityForm kind={kind} id={id} slot={slot} host={host} /></SignedIn>
              </BladesContext>
            );
          });
  await server.settle();
  return { slot: () => slot, server };
}

afterEach(() => { cleanup(); calls.length = 0; vi.clearAllMocks(); });

describe("the one form, read", () => {
  it("renders the sections from the row in order: identity, classification, placement, tags", async () => {
    await mount("system", uuidFor("ef-sys"));
    const form = await screen.findByTestId("entity-form");
    const eyebrows = within(form).getAllByText(/^(Identity|Classification|Placement|Tags)$/).map((e) => e.textContent);
    expect(eyebrows).toEqual(["Identity", "Classification", "Placement", "Tags"]);
    // The catalog's labels, never the handles (#870): the type and the
    // standard read as an operator names them.
    expect(within(form).getByText("Huddle")).toBeTruthy();
    expect(within(form).getByText("Huddle Room Standard")).toBeTruthy();
    expect(within(form).queryByText("huddle-room")).toBeNull();
    // Placement reads the location's label, resolved by id, so the label
    // shows twice: once as the system's own label, once as where it sits.
    expect(within(form).getAllByText("Huddle Room").length).toBe(2);
    expect(within(form).getByText("Location")).toBeTruthy();
  });
});

describe("the one form reads labels, not handles (#870)", () => {
  it("names a location's type by its catalog label", async () => {
    await mount("location", uuidFor("ef-room"));
    const form = await screen.findByTestId("entity-form");
    expect(within(form).getByText("Room")).toBeTruthy();
    expect(within(form).queryByText("room")).toBeNull();
  });
});

describe("the one form in a blade is the glance (#872)", () => {
  // Configuration (slots, properties and their cascade) lives on the
  // workspace's Configure tab; the blade keeps what an operator who landed
  // from a row needs. A system's or component's location is the blade's own
  // location card, so the form does not say it a second time.
  // A blade shows what the page shows (#2423): the form is the same in
  // every host, panels and placement included.
  it("renders the same sections in a blade as on a page, the configuration panels included", async () => {
    await mountHost("system", uuidFor("ef-sys"), "blade");
    const form = await screen.findByTestId("entity-form");
    const eyebrows = within(form).getAllByText(/^(Identity|Classification|Placement|Tags)$/).map((e) => e.textContent);
    expect(eyebrows).toEqual(["Identity", "Classification", "Placement", "Tags"]);
    expect(within(form).getByText("Slots")).toBeTruthy();
  });

  it("keeps the configuration panels on the page host", async () => {
    await mountHost("system", uuidFor("ef-sys"), "page");
    const form = await screen.findByTestId("entity-form");
    expect(within(form).getByText("Slots")).toBeTruthy();
  });
});

describe("the one form, gated by what the server says of this row", () => {
  // The permission says the caller may update systems SOMEWHERE; the row's own
  // actions say whether that reaches this one. A scoped operator reading a
  // system outside their update scope was offered Edit, and every Save was a
  // 403. The blade gated on the row before the form took the job over.
  it("does not offer edit on a row the caller's update does not reach", async () => {
    const { slot } = await mount("system", uuidFor("ef-sys"), updaterOnly, []);
    await screen.findByTestId("entity-form");
    expect(slot().editable()).toBe(false);
  });

  // The server annotates a row with create, update and delete only
  // (internal/api/rowactions.go treeActions). Rename and move are not in that
  // vocabulary, so their absence from a row says nothing: reading it as "not
  // allowed" took rename and move away from the owner on every row.
  it("still offers rename and move, which the row's actions never name, to a caller holding them", async () => {
    const { slot } = await mount("location", uuidFor("ef-room"), owner);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await waitFor(() => expect(within(form).getByRole("button", { name: /check/i })).toBeTruthy());
  });
});

describe("the one form, saving", () => {
  // Explore, the blade title and the workspace header all read the fleet view,
  // not the kind's list. A save that refreshed only the list left every one of
  // them showing the old label until the window was refocused.
  it("refreshes the fleet view as well as the list, so what is drawn behind the form follows it", async () => {
    const { slot } = await mount("location", uuidFor("ef-room"));
    await screen.findByTestId("entity-form");
    vi.mocked(revalidate).mockClear();
    slot().begin();
    flush();
    await slot().save();
    expect(revalidated()).toContain("locations");
    expect(revalidated()).toContain("fleet-view");
  });
});

describe("the one form, editing", () => {
  it("begins on the host's slot and turns the fields into controls, the rename gate included", async () => {
    const { slot } = await mount("system", uuidFor("ef-sys"));
    const form = await screen.findByTestId("entity-form");
    expect(slot().editable()).toBe(true);
    slot().begin();
    flush();
    await waitFor(() => expect(within(form).getByRole("combobox", { name: /standard/i })).toBeTruthy());
    // The owner holds rename, so the name is an input beside its precheck.
    expect(within(form).getByRole("button", { name: /check/i })).toBeTruthy();
  });

  it("keeps the name read-only for a caller holding update but not rename", async () => {
    const { slot } = await mount("system", uuidFor("ef-sys"), updaterOnly);
    const form = await screen.findByTestId("entity-form");
    expect(slot().editable()).toBe(true);
    slot().begin();
    flush();
    await waitFor(() => expect(within(form).getByRole("combobox", { name: /standard/i })).toBeTruthy());
    expect(within(form).queryByRole("button", { name: /check/i })).toBeNull();
    expect(within(form).queryByDisplayValue("huddle")).toBeNull();
    expect(within(form).getByText(/Renaming needs the rename permission/)).toBeTruthy();
  });

  it("saves in the ruled order, move then rename then update, all addressed by uuid", async () => {
    const { slot } = await mount("location", uuidFor("ef-room"));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const par = await within(form).findByLabelText("Parent");
    // The places arrive a moment after the form opens; the picker names the stored parent once they have.
    await waitFor(() => expect(treeValue(par)).toBe("West Building"));
    await pickTree(par, "Headquarters");
    const name = within(form).getByDisplayValue("huddle-room");
    fireEvent.input(name, { target: { value: "huddle-2" } });
    // Only a change is written (#4182), so the update needs one of its own.
    fireEvent.input(within(form).getByLabelText("Label"), { target: { value: "Huddle 2" } });
    await slot().save();
    expect(calls).toEqual([
      `move:${uuidFor("ef-room")}:${uuidFor("ef-hq")}`,
      `rename:${uuidFor("ef-room")}:huddle-2`,
      `update:${uuidFor("ef-room")}`,
    ]);
    expect(slot().editing()).toBe(false);
  });
});

describe("a place picked back after a half-saved save (#4184)", () => {
  it("is sent, though the page still reads the old row", async () => {
    const locations = await import("../lib/locations");
    const { slot } = await mount("location", uuidFor("ef-room"));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const par = await within(form).findByLabelText("Parent");
    await waitFor(() => expect(treeValue(par)).toBe("West Building"));
    await pickTree(par, "Headquarters");
    fireEvent.input(within(form).getByDisplayValue("huddle-room"), { target: { value: "huddle-2" } });
    vi.mocked(locations.renameLocation).mockRejectedValueOnce(new Error("refused"));
    await slot().save().catch(() => {});
    calls.length = 0;
    fireEvent.input(within(form).getByDisplayValue("huddle-2"), { target: { value: "huddle-room" } });
    await pickTree(par, "West Building");
    await slot().save().catch(() => {});
    expect(calls).toEqual([`move:${uuidFor("ef-room")}:${uuidFor("ef-west")}`]);
  });
});

describe("a component's memberships, editable from its own face (#767)", () => {
  // A component's system on create is its primary MEMBERSHIP. The routes to
  // change it already exist (add, remove, setPrimary); the edit face is where
  // the operator who made the binding looks for it.
  const comp = uuidFor("mf-mic");
  const alpha = uuidFor("mf-alpha");
  const beta = uuidFor("mf-beta");
  const gamma = uuidFor("mf-gamma");
  const member = (system_id: string, system: string, primary: boolean) => ({ component: "mic", component_id: comp, component_health: "healthy", primary, system, system_id, system_count: 1 });
  const readerOnly: Me = { user: { id: "u-rd", kind: "person" }, person: { username: "rd" }, permissions: ["component:read", "component:update", "system:read", "location:read", "tag:read", "product:read"], grants: [] };

  // Answers every membership write 204, or refuses the PUT with the status given.
  function memberWrites(refuse?: { status: number; detail: string }): Table {
    return {
      "PUT /systems/{name}/members/{component}": () =>
        refuse ? reply({ title: "Forbidden", status: refuse.status, detail: refuse.detail }, refuse.status) : reply(null, 204),
      "DELETE /systems/{name}/members/{component}": () => reply(null, 204),
      "POST /systems/{name}/members/{component}:setPrimary": () => reply(null, 204),
      "PATCH /components/{name}": {},
    };
  }

  async function mountComponent(me: Me = owner, memberships = [member(alpha, "alpha", true), member(gamma, "gamma", false)], routes: Table = {}) {
    const server = serve({
      ...panels,
      "/auth/me": me,
      "/systems": {
        systems: [
          { id: alpha, name: "alpha", label: "Alpha Room", actions: ["update"] },
          { id: beta, name: "beta", label: "Beta Room", actions: ["update"] },
          { id: gamma, name: "gamma", label: "Gamma Room", actions: ["update"] },
        ],
      },
      "/components": {
        components: [
          { id: comp, name: "mic", label: "Mic", product: "generic-device", system: "alpha", system_id: alpha, system_count: memberships.length, actions: ["create", "update", "delete"] },
        ],
      },
      "/components/{name}/memberships": { memberships },
      "/locations": { locations: [] },
      "/products": { products: [{ id: uuidFor("mf-prod"), name: "generic-device", label: "Generic Device" }] },
      "/tags": { tags: [] },
      ...routes,
    });
    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
            slot = createEditSlot();
            return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind="component" id={comp} slot={slot} host="blade" /></SignedIn></BladesContext>;
          });
    await server.settle();
    const writes = () => server.calls.filter((c) => c.method !== "GET" && c.path.includes("/members/")).map((c) => ({ method: c.method, path: c.path }));
    return { slot: () => slot, server, writes };
  }

  // A system the reader cannot open is named with no id (#3869): there is
  // nothing to remove or make primary by, so it is a plain chip.
  it("names a membership the reader cannot open, with no way to remove it, and leaves it on save", async () => {
    const hidden = { component: "mic", component_id: comp, component_health: "healthy", primary: true, system: "vault", system_label: "Vault AV", system_count: 2 } as unknown as ReturnType<typeof member>;
    const { slot, writes } = await mountComponent(owner, [hidden, member(gamma, "gamma", false)], memberWrites());
    expect(screen.getByText("Vault AV")).toBeTruthy();
    slot().begin();
    flush();
    expect(await screen.findByRole("button", { name: "Remove Gamma Room" })).toBeTruthy();
    const chip = screen.getByText("Vault AV").closest(".badge") as HTMLElement;
    expect(within(chip).getByText("primary")).toBeTruthy();
    expect(within(chip).queryByRole("button")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Remove Gamma Room" }));
    await slot().save();
    await waitFor(() => expect(writes()).toEqual([{ method: "DELETE", path: `/systems/${gamma}/members/${comp}` }]));
  });

  it("says where a component sits by name when the reader cannot open the location", async () => {
    await mountComponent(owner, [], {
      "/components": { components: [{ id: comp, name: "mic", label: "Mic", product: "generic-device", location: "vault", location_label: "Records Vault", location_withheld: true, system_count: 0, actions: ["update"] }] },
      // Another location the reader can open shares the name.
      "/locations": { locations: [{ id: uuidFor("mf-other"), name: "vault", label: "Wine Vault", location_type: "room" }] },
    });
    expect(await screen.findByText("Records Vault")).toBeTruthy();
    expect(screen.queryByText("Wine Vault")).toBeNull();
  });

  const alsoServes = (form: HTMLElement) => within(form).findByRole("combobox", { name: "Also serves..." });

  it("shows the memberships in edit as chips, the primary marked, with its own controls", async () => {
    const { slot } = await mountComponent();
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await alsoServes(form);
    expect(within(form).getByRole("button", { name: /remove alpha room/i })).toBeTruthy();
    expect(within(form).getByRole("button", { name: /remove gamma room/i })).toBeTruthy();
    const primary = within(form).getByRole("combobox", { name: "Primary system" }) as HTMLSelectElement;
    await waitFor(() => expect(primary.value).toBe(alpha));
  });

  // The defect (#1804): choosing another system in the old single select ADDED
  // a membership and silently made it primary. Adding is now its own control and
  // it does not touch the primary.
  it("Also serves... adds a membership and leaves the primary alone", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await alsoServes(form), "Beta Room");
    await slot().save();
    expect(writes()).toEqual([{ method: "PUT", path: `/systems/${beta}/members/${comp}` }]);
    expect(slot().editing()).toBe(false);
  });

  it("a system the component is already in is not offered to Also serves...", async () => {
    const { slot } = await mountComponent();
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const options = await typeInPicker(await alsoServes(form), "Room");
    expect(options.map((o) => o.replace(/\s.*$/, ""))).toEqual(["Beta"]);
  });

  it("making a staged system primary is its own control: PUT then :setPrimary, addressed by uuid", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await alsoServes(form), "Beta Room");
    fireEvent.change(within(form).getByRole("combobox", { name: "Primary system" }), { target: { value: beta } });
    await slot().save();
    expect(writes()).toEqual([
      { method: "PUT", path: `/systems/${beta}/members/${comp}` },
      { method: "POST", path: `/systems/${beta}/members/${comp}:setPrimary` },
    ]);
  });

  it("changing the primary among its memberships skips the PUT and only moves the primary", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.change(await within(form).findByRole("combobox", { name: "Primary system" }), { target: { value: gamma } });
    await slot().save();
    expect(writes()).toEqual([{ method: "POST", path: `/systems/${gamma}/members/${comp}:setPrimary` }]);
  });

  it("sends the old primary picked back after a lost answer the page could not read past (#4184)", async () => {
    let down = false;
    let lose = true;
    const held = [member(alpha, "alpha", true), member(gamma, "gamma", false)];
    const { slot, writes } = await mountComponent(owner, held, {
      ...memberWrites(),
      "/components/{name}/memberships": () => {
        if (down) throw new TypeError("network error");
        return { memberships: held };
      },
      "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
        held.splice(0, held.length, ...held.map((m) => ({ ...m, primary: m.system_id === req.params.name })));
        if (lose) {
          lose = false;
          down = true;
          throw new TypeError("network error");
        }
        return reply(null, 204);
      },
    });
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const primary = await within(form).findByRole("combobox", { name: "Primary system" });
    fireEvent.change(primary, { target: { value: gamma } });
    await slot().save().catch(() => {});
    fireEvent.change(primary, { target: { value: alpha } });
    // Still unreachable: the Save stops, and does not close as saved.
    await slot().save().catch(() => {});
    expect(slot().editing()).toBe(true);
    down = false;
    await slot().save();
    expect(writes().at(-1)).toEqual({ method: "POST", path: `/systems/${alpha}/members/${comp}:setPrimary` });
  });

  it("removing a chip staged as primary removes it and promotes nothing", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.change(await within(form).findByRole("combobox", { name: "Primary system" }), { target: { value: gamma } });
    fireEvent.click(await within(form).findByRole("button", { name: /remove gamma/i }));
    await slot().save();
    const w = writes();
    expect(w).toContainEqual({ method: "DELETE", path: `/systems/${gamma}/members/${comp}` });
    expect(w.some((x) => x.path.endsWith(":setPrimary") && x.path.includes(gamma))).toBe(false);
  });

  it("removing the only membership issues DELETE on it", async () => {
    const { slot, writes } = await mountComponent(owner, [member(alpha, "alpha", true)], memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: /remove alpha room/i }));
    await slot().save();
    expect(writes()).toEqual([{ method: "DELETE", path: `/systems/${alpha}/members/${comp}` }]);
  });

  it("removing a chip issues DELETE on that membership only", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: /remove gamma room/i }));
    await slot().save();
    expect(writes()).toEqual([{ method: "DELETE", path: `/systems/${gamma}/members/${comp}` }]);
  });

  // The staged memberships are drafts like the form's own fields (#854): a
  // tab switch after changing only a membership asks before dropping it.
  it("a staged Also serves... alone makes the face dirty", async () => {
    const { slot } = await mountComponent();
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    expect(slot().dirty()).toBe(false);
    await pickInPicker(await alsoServes(form), "Beta Room");
    expect(slot().dirty()).toBe(true);
  });

  it("a removed chip alone makes the face dirty", async () => {
    const { slot } = await mountComponent();
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    expect(slot().dirty()).toBe(false);
    fireEvent.click(await within(form).findByRole("button", { name: /remove gamma room/i }));
    expect(slot().dirty()).toBe(true);
  });

  it("writes nothing when the memberships were not touched", async () => {
    const { slot, writes } = await mountComponent(owner, undefined, memberWrites());
    await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await slot().save();
    expect(writes()).toEqual([]);
  });

  it("is read-only without system:update, and still shows the memberships", async () => {
    const { slot } = await mountComponent(readerOnly);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await waitFor(() => expect(within(form).getByText("Alpha Room")).toBeTruthy());
    expect(within(form).getByText("Gamma Room")).toBeTruthy();
    expect(within(form).queryByRole("combobox", { name: "Also serves..." })).toBeNull();
    expect(within(form).queryByRole("button", { name: /remove gamma room/i })).toBeNull();
    expect(within(form).getByText(/needs.*system:update/i)).toBeTruthy();
  });

  // The refusal rides the slot's saveError, which every host draws beside Save
  // (SaveError, #854), so it is in sight on a form scrolled to its last section.
  it("records the server's refusal for the footer and leaves the face in edit", async () => {
    const { slot } = await mountComponent(owner, undefined, memberWrites({ status: 403, detail: "you may read system beta but not update it" }));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await alsoServes(form), "Beta Room");
    await expect(slot().save()).rejects.toBeTruthy();
    expect(slot().saveError()).toContain("you may read system beta but not update it");
    expect(slot().editing()).toBe(true);
  });

  it("refreshes both ends of the relation, so a system's member list follows without a reload", async () => {
    const { slot } = await mountComponent(owner, undefined, memberWrites());
    const form = await screen.findByTestId("entity-form");
    vi.mocked(revalidate).mockClear();
    slot().begin();
    flush();
    await pickInPicker(await alsoServes(form), "Beta Room");
    await slot().save();
    expect(revalidated()).toContain("system-members");
    expect(revalidated()).toContain("component-systems");
    expect(revalidated()).toContain("components");
  });
});

describe("Move to... on a component's and a system's edit face (#1804)", () => {
  const comp = uuidFor("mv-mic");
  const alpha = uuidFor("mv-alpha");
  const beta = uuidFor("mv-beta");
  const roomA = uuidFor("mv-room-a");
  const roomB = uuidFor("mv-room-b");
  const hq = uuidFor("mv-hq");
  const mover: Me = { user: { id: "u-mv", kind: "person" }, person: { username: "mv" }, permissions: ["component:read", "component:update", "component:move", "system:read", "system:update", "system:move", "location:read", "tag:read", "product:read"], grants: [] };
  const noMove: Me = { ...mover, permissions: mover.permissions.filter((p) => !p.endsWith(":move")) };

  type Call = { method: string; path: string; body?: unknown };

  // Answers a move 200, or refuses it with the status given; the membership
  // writes answer 204.
  function moveWrites(refuse?: { status: number; detail: string }): Table {
    const move = () => (refuse ? reply({ title: "x", status: refuse.status, detail: refuse.detail }, refuse.status) : {});
    return {
      "POST /components/{name}:move": move,
      "POST /systems/{name}:move": move,
      "PUT /systems/{name}/members/{component}": () => reply(null, 204),
      "PATCH /components/{name}": {},
    };
  }

  async function mountKind(kind: "component" | "system", me: Me, routes: Table = moveWrites(), rowMoves: string[] = ["move"]) {
    const server = serve({
      ...panels,
      "/auth/me": me,
      "/systems": {
        systems: [
          { id: alpha, name: "alpha", label: "Alpha", location_id: roomA, actions: ["create", "update", "delete", ...rowMoves] },
          { id: beta, name: "beta", label: "Beta", location_id: roomB, actions: ["create", "update", "delete", ...rowMoves] },
        ],
      },
      "/components": {
        components: [
          { id: comp, name: "mic", label: "Mic", product: "generic-device", system: "alpha", system_id: alpha, location_id: roomA, system_count: 1, actions: ["create", "update", "delete"] },
        ],
      },
      "/components/{name}/memberships": { memberships: [{ component: "mic", component_id: comp, component_health: "healthy", primary: true, system: "alpha", system_id: alpha, system_count: 1 }] },
      "/locations": {
        locations: [
          { id: hq, name: "hq", label: "HQ", location_type: "campus", parent_id: null, actions: ["update"] },
          { id: roomA, name: "room-a", label: "Boardroom A", location_type: "room", parent_id: hq, actions: ["update"] },
          { id: roomB, name: "room-b", label: "Boardroom B", location_type: "room", parent_id: hq, actions: ["update"] },
        ],
      },
      "/products": { products: [{ id: uuidFor("mv-prod"), name: "generic-device", label: "Generic Device" }] },
      "/standards": { standards: [] },
      "/system-types": { system_types: [] },
      "/tags": { tags: [] },
      "/systems/{name}/slots": { slots: [] },
      "/systems/{name}/member-systems": { members: [] },
      "/systems/{name}/properties": { properties: [] },
      ...routes,
    });
    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
            slot = createEditSlot();
            return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind={kind} id={kind === "component" ? comp : alpha} slot={slot} host="page" /></SignedIn></BladesContext>;
          });
    await server.settle();
    return { slot: () => slot, server, moves: () => server.calls.filter((c) => c.path.endsWith(":move")).map((c) => ({ method: c.method, path: c.path, body: c.body })), calls: () => server.calls as Call[] };
  }

  it("a component's face moves it to another place through :move, by uuid, with the place's ancestry shown", async () => {
    const { slot, moves } = await mountKind("component", mover);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    const dest = within(form).getByRole("combobox", { name: "Destination" });
    const offered = await typeInPicker(dest, "Boardroom B");
    expect(offered[0]).toContain("HQ");
    await pickInPicker(dest, "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(moves()).toEqual([{ method: "POST", path: `/components/${comp}:move`, body: { location: roomB } }]));
    // The face stays in edit and on the entity.
    expect(slot().editing()).toBe(true);
  });

  it("a system's face moves it to another place through its own :move", async () => {
    const { slot, moves } = await mountKind("system", mover);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(moves()).toEqual([{ method: "POST", path: `/systems/${alpha}:move`, body: { location: roomB } }]));
  });

  // The permission is held somewhere, but not on this row (#4569).
  it("offers no Move to where the system's row does not say move", async () => {
    const { slot } = await mountKind("system", mover, moveWrites(), []);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    expect(within(form).queryByRole("button", { name: "Move to..." })).toBeNull();
  });

  it("a refused move reads in place and the face stays in edit", async () => {
    const { slot } = await mountKind("system", mover, moveWrites({ status: 422, detail: "the destination location is outside your scope" }));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    expect((await within(form).findByRole("alert")).textContent).toContain("outside your scope");
    expect(slot().editing()).toBe(true);
  });

  it("a move refreshes the entity, the fleet view and the memberships", async () => {
    const { slot } = await mountKind("component", mover);
    const form = await screen.findByTestId("entity-form");
    vi.mocked(revalidate).mockClear();
    slot().begin();
    flush();
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(revalidated()).toContain("components"));
    expect(revalidated()).toContain("component-systems");
  });

  it("a location move keeps the staged membership changes for Save (#4397)", async () => {
    const { slot, calls } = await mountKind("component", mover);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), "Beta");
    expect(slot().dirty()).toBe(true);
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(calls().some((c) => c.path.endsWith(":move"))).toBe(true));
    await waitFor(() => expect(revalidated()).toContain("component-systems"));
    expect(within(form).getByRole("button", { name: "Remove Beta" })).toBeTruthy();
    expect(slot().dirty()).toBe(true);
    await slot().save();
    expect(calls().filter((c) => c.path.includes("/members/")).map((c) => `${c.method} ${c.path}`)).toEqual([`PUT /systems/${beta}/members/${comp}`]);
  });

  it("a move that gets no answer keeps the staged membership changes (#4184)", async () => {
    const { slot } = await mountKind("component", mover, {
      ...moveWrites(),
      "POST /components/{name}:move": () => {
        throw new TypeError("network error");
      },
    });
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), "Beta");
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await within(form).findByRole("alert");
    await waitFor(() => expect(revalidated()).toContain("component-systems"));
    expect(slot().dirty()).toBe(true);
  });

  it("a system staged and then joined by a half-done move shows once (#4184)", async () => {
    let held = [{ component: "mic", component_id: comp, component_health: "healthy", primary: true, system: "alpha", system_id: alpha, system_count: 1 }];
    const { slot } = await mountKind("component", mover, {
      "/components/{name}/memberships": () => ({ memberships: held }),
      "PUT /systems/{name}/members/{component}": () => {
        held = [...held, { ...held[0], primary: false, system: "beta", system_id: beta }];
        return reply(null, 204);
      },
      "POST /systems/{name}/members/{component}:setPrimary": () => {
        held = held.map((m) => ({ ...m, primary: m.system_id === beta }));
        return reply(null, 204);
      },
      "DELETE /systems/{name}/members/{component}": () => reply({ title: "Conflict", status: 409, detail: "not now" }, 409),
    });
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), "Beta");
    fireEvent.click(await within(form).findByRole("button", { name: "Move to..." }));
    fireEvent.click(within(form).getByRole("radio", { name: "Another system" }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), "Beta");
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await within(form).findByRole("alert");
    await waitFor(() => expect(within(form).getAllByRole("button", { name: "Remove Beta" })).toHaveLength(1));
    // Taking it off takes it off: nothing staged is left under it.
    fireEvent.click(within(form).getByRole("button", { name: "Remove Beta" }));
    expect(within(form).queryByRole("button", { name: "Remove Beta" })).toBeNull();
  });

  it("is withheld without <kind>:move", async () => {
    const { slot } = await mountKind("component", noMove);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await within(form).findByRole("combobox", { name: "Also serves..." });
    expect(within(form).queryByRole("button", { name: "Move to..." })).toBeNull();
  });

  it("Also serves... is not a move: it labels itself and calls no :move", async () => {
    const { slot, calls } = await mountKind("component", mover);
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), "Beta");
    await slot().save();
    expect(calls().some((c) => c.path.endsWith(":move"))).toBe(false);
    expect(calls().filter((c) => c.path.includes("/members/"))[0]).toMatchObject({ method: "PUT", path: `/systems/${beta}/members/${comp}` });
  });
});

describe("the one form, empty", () => {
  async function mountCreate(kind: "system" | "location" | "component", under?: string, onCancel: () => void = () => {}, locationTypes: unknown[] = [{ id: uuidFor("t-room"), name: "room", label: "Room", allowed_parent_types: ["building"] }], routes: Table = {}) {
    const server = serve({
      ...panels,
      "/auth/me": owner,
      "/systems": { systems: [] },
      "/locations": {
        locations: [
          { id: uuidFor("ef-hq"), name: "hq", label: "Headquarters", location_type: "campus", parent_id: null, actions: ["update"] },
          { id: uuidFor("ef-west"), name: "west", label: "West Building", location_type: "building", parent_id: uuidFor("ef-hq"), actions: ["update"] },
        ],
      },
      "/location-types": { location_types: locationTypes },
      "/standards": { standards: [] },
      "/system-types": { system_types: [{ id: uuidFor("st-collab"), name: "collaboration", label: "Collaboration" }] },
      "/products": { products: [] },
      "POST /systems:renderLabel": { name: "my-system", label: "My System", rule: "global" },
      ...routes,
    });
    window.history.pushState({}, "", "/x");
    render(() => <SignedIn><EntityCreateForm kind={kind} under={under} onCreated={() => {}} onCancel={onCancel} /></SignedIn>);
    await server.settle();
    return server;
  }

  it("renders what and where before identity, and the create verb named for the kind", async () => {
    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const eyebrows = within(form).getAllByText(/^(Classification|Placement|Identity|Tags)$/).map((e) => e.textContent);
    // Nothing that waits for the entity to exist is drawn disabled (#2440).
    expect(eyebrows).toEqual(["Classification", "Placement", "Identity"]);
    expect(within(form).getByRole("button", { name: /create system/i })).toBeTruthy();
  });

  it("offers only updatable systems under Inside system, and creates with member_of", async () => {
    const asked: Record<string, unknown>[] = [];
    const outer = uuidFor("ef-outer");
    const server = await mountCreate("system", undefined, undefined, undefined, {
      "/systems": {
        systems: [
          { id: outer, name: "boardroom", label: "Boardroom", location_id: uuidFor("ef-west"), parent_id: null, actions: ["update"] },
          { id: uuidFor("ef-shut"), name: "vault", label: "Vault", location_id: uuidFor("ef-west"), parent_id: null, actions: [] },
        ],
      },
      "POST /systems:renderLabel": (req: Req) => {
        asked.push(req.body as Record<string, unknown>);
        return { name: "boardroom-collaboration", label: "Boardroom Collaboration", rule: "global" };
      },
    });
    const form = await screen.findByTestId("entity-create-form");
    const inside = within(form).getByLabelText("Inside system");
    await pickTree(within(form).getByLabelText("Type"), "Collaboration");
    await expect(pickTree(inside, "Vault")).rejects.toThrow();
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    await pickTree(inside, "Boardroom");
    await waitFor(() => expect(asked.at(-1)).toMatchObject({ member_of: outer }));
    await server.settle();
    // Held while the name is still being answered.
    const submit = within(form).getByRole("button", { name: /create system/i });
    await waitFor(() => expect(submit).not.toBeDisabled());
    fireEvent.click(submit);
    await waitFor(() => expect(vi.mocked(createSystem)).toHaveBeenLastCalledWith(expect.objectContaining({ member_of: outer })));
  });

  it("names the outer system's location beside the name, until a location is picked", async () => {
    const outer = uuidFor("ef-outer");
    await mountCreate("system", undefined, undefined, undefined, {
      "/systems": { systems: [{ id: outer, name: "boardroom", label: "Boardroom", location_id: uuidFor("ef-west"), actions: ["update"] }] },
    });
    const form = await screen.findByTestId("entity-create-form");
    await pickTree(within(form).getByLabelText("Type"), "Collaboration");
    await pickTree(within(form).getByLabelText("Inside system"), "Boardroom");
    await waitFor(() => expect(within(form).getByText(/Unique at Headquarters \/ West Building\./)).toBeTruthy());
    await pickTree(within(form).getByLabelText("Location"), "Headquarters");
    await waitFor(() => expect(within(form).getByText(/Unique at Headquarters\./)).toBeTruthy());
  });

  it("prefills the placement from `under`, the explorer's create-where-you-stand", async () => {
    await mountCreate("system", uuidFor("ef-west"));
    const form = await screen.findByTestId("entity-create-form");
    const location = within(form).getByLabelText("Location");
    await waitFor(() => expect(treeValue(location)).toBe("West Building"));
  });

  // An unclassified system is a refusal the server gives on every ask (a 422
  // the browser logs as a failed request, #1548), so the form does not ask
  // until a type or a typed name gives the question an answer, and reads the
  // hint from the fact it already holds.
  it("asks no label draft for an unclassified system, and still says to type a name", async () => {
    const asked: string[] = [];
    await mountCreate("system", undefined, undefined, undefined, {
      "POST /systems:renderLabel": (req: Req) => {
        asked.push(req.path);
        return { name: "collaboration", ordinal: 1, label: "Collaboration", rule: "global" };
      },
    });
    const form = await screen.findByTestId("entity-create-form");
    await waitFor(() => expect(within(form).getByText(/This system is unclassified or its type chain sets no stem/)).toBeTruthy());
    expect(asked).toEqual([]);

    await pickTree(within(form).getByLabelText("Type"), "Collaboration");
    await waitFor(() => expect(asked.length).toBe(1));
    expect(asked[0]).toContain("/systems:renderLabel");
  });

  it("asks once a name is typed on an unclassified system, since the label rule can still render it", async () => {
    const asked: Record<string, unknown>[] = [];
    await mountCreate("system", undefined, undefined, undefined, {
      "POST /systems:renderLabel": (req: Req) => {
        asked.push(req.body as Record<string, unknown>);
        return { name: "one-off", label: "One Off", rule: "global" };
      },
    });
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "one-off" } });
    await waitFor(() => expect(asked.length).toBe(1));
    expect(asked[0].name).toBe("one-off");
    expect(asked[0].system_type_id).toBeUndefined();
  });

  // #2465: every shipped location type carries no name rule, so a nameless
  // :renderLabel for one is a guaranteed 422 the browser logs as a console
  // error. The type list already says whether the type names rows
  // (name_rule absent = an operator names every one), so the form does not ask.
  it("asks no nameless draft for a location type with no name rule, and asks once a name is typed", async () => {
    const asked: Record<string, unknown>[] = [];
    await mountCreate("location", uuidFor("ef-west"), undefined, undefined, {
      "POST /locations:renderLabel": (req: Req) => {
        asked.push(req.body as Record<string, unknown>);
        return { name: "boardroom", label: "Boardroom", rule: "{{title (words .Name)}}" };
      },
    });
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.change(within(form).getByRole("combobox", { name: /location type/i }), { target: { value: "room" } });
    await waitFor(() => expect(within(form).getByText(/This type carries no name rule/)).toBeTruthy());
    expect(asked).toEqual([]);

    fireEvent.input(within(form).getByPlaceholderText("north-wing"), { target: { value: "boardroom" } });
    await waitFor(() => expect(asked.length).toBe(1));
    expect(asked[0].name).toBe("boardroom");
  });

  it("asks the nameless draft for a location type that has a name rule", async () => {
    const asked: Record<string, unknown>[] = [];
    await mountCreate("location", uuidFor("ef-west"), () => {}, [{ id: uuidFor("t-deck"), name: "deck", label: "Deck", allowed_parent_types: ["building"], name_rule: { stem: "deck" } }], {
      "POST /locations:renderLabel": (req: Req) => {
        asked.push(req.body as Record<string, unknown>);
        return { name: "deck-1", ordinal: 1, label: "Deck 1", rule: "r" };
      },
    });
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.change(within(form).getByRole("combobox", { name: /location type/i }), { target: { value: "deck" } });
    await waitFor(() => expect(asked.length).toBe(1));
    expect(asked[0].name).toBeUndefined();
  });

  it("prefills a location's parent from `under`", async () => {
    await mountCreate("location", uuidFor("ef-west"));
    const form = await screen.findByTestId("entity-create-form");
    const parent = within(form).getByLabelText("Parent");
    await waitFor(() => expect(treeValue(parent)).toBe("West Building"));
  });

  it("draws Cancel and Create in one FormActionBar inline rail, Create last", async () => {
    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const cancel = within(form).getByRole("button", { name: /cancel/i });
    const create = within(form).getByRole("button", { name: /create system/i });
    const rail = cancel.closest(".border-t.border-base-300.pt-4");
    expect(rail).toBeTruthy();
    expect(rail!.contains(create)).toBe(true);
    // Both right-aligned together, Cancel before Create: the template face's rail.
    expect(cancel.parentElement).toBe(create.parentElement);
    expect(cancel.parentElement!.classList.contains("ml-auto")).toBe(true);
    expect(cancel.compareDocumentPosition(create) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // A form that cannot be submitted says which field is missing (#2440): the
  // submit stays enabled, names each gap beside the actions, marks the field
  // and focuses the first. Component, location and system faces each.
  it.each([
    ["system", "Name", /create the system/i],
    ["location", "Location type and Name", /create the location/i],
    ["component", "Product and Name", /create the component/i],
  ] as const)("an empty %s create names what is missing and focuses the first", async (kind, names, _re) => {
    await mountCreate(kind);
    const form = await screen.findByTestId("entity-create-form");
    const create = within(form).getByRole("button", { name: new RegExp(`create ${kind}`, "i") }) as HTMLButtonElement;
    expect(create.disabled).toBe(false);
    fireEvent.click(create);
    const said = await within(form).findByTestId("form-problems");
    expect(said.textContent).toContain(`fill in ${names}`);
    expect(vi.mocked(createSystem)).not.toHaveBeenCalled();
    const first = kind === "location" ? within(form).getByRole("combobox", { name: /location type/i }) : kind === "component" ? within(form).getByRole("combobox", { name: /product/i }) : within(form).getByPlaceholderText("main-stage");
    await waitFor(() => expect(document.activeElement).toBe(first));
  });

  it("draws the action bar last, with no disabled section below it", async () => {
    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const create = within(form).getByRole("button", { name: /create system/i });
    expect(form.textContent!.slice(form.textContent!.indexOf("Create system"))).not.toMatch(/Available once/);
    expect(create.closest("form")!.lastElementChild!.contains(create) || create.parentElement!.parentElement!.parentElement === form).toBe(true);
  });

  it("Cancel calls onCancel", async () => {
    const onCancel = vi.fn();
    await mountCreate("system", undefined, onCancel);
    const form = await screen.findByTestId("entity-create-form");
    fireEvent.click(within(form).getByRole("button", { name: /cancel/i }));
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it("stops naming the name once one is typed, and names it again when cleared (penIncomplete)", async () => {
    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const create = within(form).getByRole("button", { name: /create system/i }) as HTMLButtonElement;
    fireEvent.click(create);
    expect((await within(form).findByTestId("form-problems")).textContent).toContain("Name");

    fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "my-system" } });
    await waitFor(() => expect(within(form).queryByTestId("form-problems")).toBeNull());

    fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "" } });
    await waitFor(() => expect(within(form).getByTestId("form-problems")).toBeTruthy());
  });

  it("disables Create while the create call is in-flight (busy gate)", async () => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    let resolveCreate!: (val: any) => void;
    vi.mocked(createSystem).mockImplementationOnce(() => new Promise(r => { resolveCreate = r; }));

    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const create = within(form).getByRole("button", { name: /create system/i }) as HTMLButtonElement;

    fireEvent.input(within(form).getByPlaceholderText("main-stage"), { target: { value: "my-system" } });

    fireEvent.click(create);
    await waitFor(() => expect(create.disabled).toBe(true)); // busy

    resolveCreate({ id: "new-id" });
  });

  it("Enter in a text field submits when ready and does not submit when disabled", async () => {
    // fireEvent.submit simulates the submit event that pressing Enter fires
    // via the hidden type=submit button; JSDOM's keydown → implicit submission
    // path is not reachable from synthetic events, so we test the handler
    // directly and verify the hidden button exists in the DOM.
    await mountCreate("system");
    const form = await screen.findByTestId("entity-create-form");
    const nameInput = within(form).getByPlaceholderText("main-stage");
    const hiddenSubmit = form.querySelector('button[type="submit"].sr-only') as HTMLButtonElement;
    expect(hiddenSubmit).toBeTruthy(); // the hidden button that makes Enter work

    // disabled: submit handler guards the disabled check
    fireEvent.submit(form);
    expect(vi.mocked(createSystem)).not.toHaveBeenCalled();

    // type a name so the form is ready, then submit fires create
    fireEvent.input(nameInput, { target: { value: "my-system" } });
    await waitFor(() => expect((within(form).getByRole("button", { name: /create system/i }) as HTMLButtonElement).disabled).toBe(false));

    fireEvent.submit(form);
    await waitFor(() => expect(vi.mocked(createSystem)).toHaveBeenCalledOnce());
  });
});

describe("the one form, system rename precheck", () => {
  it("checks the name with the system's own rename, by its id, not with its placement (#3008)", async () => {
    const mockCheckFn = vi.mocked(checkSystemRename);
    mockCheckFn.mockResolvedValueOnce({ valid: true, available: true });

    // Two systems at one location
    const server = serve(formApi(owner, [], {
      "/systems": {
        systems: [
          {
            id: uuidFor("parent-sys"),
            name: "parent",
            label: "Parent System",
            location_id: uuidFor("ef-room"),
            actions: ["create", "update", "delete", "rename"]
          },
          {
            id: uuidFor("child-sys"),
            name: "child",
            label: "Child System",
            location_id: uuidFor("ef-room"),
            actions: ["create", "update", "delete", "rename"]
          },
        ],
      },
      "/locations": {
        locations: [
          { id: uuidFor("ef-room"), name: "huddle-room", label: "Huddle Room", location_type: "room", parent_id: uuidFor("ef-west"), actions: ["create", "update", "delete"] },
        ],
      },
      "/location-types": { location_types: [] },
      "/standards": { standards: [] },
      "/system-types": { system_types: [] },
    }));

    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
              const blades = createBladeController();
              slot = createEditSlot();
              return (
                <BladesContext value={blades}>
                  <SignedIn><EntityForm kind="system" id={uuidFor("child-sys")} slot={slot} host="page" /></SignedIn>
                </BladesContext>
              );
            });
    await server.settle();

    const form = await screen.findByTestId("entity-form");
    slot.begin();
    flush();
    const nameInput = within(form).getByDisplayValue("child") as HTMLInputElement;
    fireEvent.input(nameInput, { target: { value: "sibling-name" } });
    const checkButton = within(form).getByRole("button", { name: /check/i });
    fireEvent.click(checkButton);

    await waitFor(() => {
      expect(mockCheckFn).toHaveBeenCalledWith(uuidFor("child-sys"), "sibling-name");
    });
  });

  it("shows an error when the check call fails", async () => {
    const mockCheckFn = vi.mocked(checkSystemRename);
    mockCheckFn.mockRejectedValueOnce(new Error("Check failed"));

    const { slot } = await mount("system", uuidFor("ef-sys"));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const nameInput = within(form).getByDisplayValue("huddle") as HTMLInputElement;
    fireEvent.input(nameInput, { target: { value: "test-name" } });
    const checkButton = within(form).getByRole("button", { name: /check/i });
    fireEvent.click(checkButton);

    await waitFor(() => {
      expect(within(form).getByText(/check failed/i)).toBeTruthy();
    });
  });

  it("shows Taken when a sibling system's name is checked", async () => {
    const mockCheckFn = vi.mocked(checkSystemRename);
    mockCheckFn.mockResolvedValueOnce({ valid: true, available: false });

    const { slot } = await mount("system", uuidFor("ef-sys"));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const nameInput = within(form).getByDisplayValue("huddle") as HTMLInputElement;
    fireEvent.input(nameInput, { target: { value: "sibling-name" } });
    const checkButton = within(form).getByRole("button", { name: /check/i });
    fireEvent.click(checkButton);

    await waitFor(() => {
      expect(within(form).getByText(/taken in this placement/i)).toBeTruthy();
    });
  });
});

describe("the one form, location rename precheck", () => {
  it("checks the name with the location's own rename, by its id, not with its parent (#3008)", async () => {
    const mockCheckFn = vi.mocked(checkLocationRename);
    mockCheckFn.mockResolvedValueOnce({ valid: true, available: true });

    const server = serve({
      ...panels,
      "/auth/me": owner,
      "/locations": {
        locations: [
          { id: uuidFor("parent-loc"), name: "parent", label: "Parent", location_type: "campus", parent_id: null, actions: ["create", "update", "delete", "rename"] },
          { id: uuidFor("child-loc"), name: "child", label: "Child", location_type: "building", parent_id: uuidFor("parent-loc"), actions: ["create", "update", "delete", "rename"] },
        ],
      },
      "/location-types": { location_types: [] },
      "/locations/{name}/properties": { properties: [] },
      "/tags": { tags: [] },
    });

    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
              const blades = createBladeController();
              slot = createEditSlot();
              return (
                <BladesContext value={blades}>
                  <SignedIn><EntityForm kind="location" id={uuidFor("child-loc")} slot={slot} host="page" /></SignedIn>
                </BladesContext>
              );
            });
    await server.settle();

    const form = await screen.findByTestId("entity-form");
    slot.begin();
    flush();
    const nameInput = within(form).getByDisplayValue("child") as HTMLInputElement;
    fireEvent.input(nameInput, { target: { value: "sibling-name" } });
    const checkButton = within(form).getByRole("button", { name: /check/i });
    fireEvent.click(checkButton);

    await waitFor(() => {
      expect(mockCheckFn).toHaveBeenCalledWith(uuidFor("child-loc"), "sibling-name");
    });
  });
});

// The form finds its row in its kind's list. When that list cannot be read it
// says so and offers Retry (#3667); it used to draw the loading block for good.
describe("the one form, when its list cannot be read", () => {
  const kinds = [
    { kind: "system", list: "/systems", id: uuidFor("ef-sys"), row: { systems: [{ id: uuidFor("ef-sys"), name: "huddle", label: "Huddle Room", actions: ["update"] }] } },
    { kind: "location", list: "/locations", id: uuidFor("ef-room"), row: { locations: [{ id: uuidFor("ef-room"), name: "huddle-room", label: "Huddle Room", location_type: "room", parent_id: null, actions: ["update"] }] } },
    { kind: "component", list: "/components", id: uuidFor("ef-mic"), row: { components: [{ id: uuidFor("ef-mic"), name: "mic", label: "Microphone", actions: ["update"] }] } },
  ] as const;

  it.each(kinds)("says so for a $kind and draws the form once Retry answers", async ({ kind, list, id, row }) => {
    let down = true;
    const server = serve(formApi(owner, ["update"], {
      "/products": { products: [] },
      "/components/{name}/memberships": { memberships: [] },
      [list]: () => (down ? reply({ title: "Bad Gateway", status: 502, detail: "the server is away" }, 502) : row),
    }));
    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
      const blades = createBladeController();
      slot = createEditSlot();
      return <BladesContext value={blades}><SignedIn><EntityForm kind={kind} id={id} slot={slot} host="page" /></SignedIn></BladesContext>;
    });
    await server.settle();
    const form = await screen.findByTestId("entity-form");
    const alert = within(form).getByRole("alert");
    expect(alert).toHaveTextContent(`Could not read this ${kind}`);
    expect(alert).toHaveTextContent("the server is away");
    expect(form.querySelector(".skeleton")).toBeNull();

    down = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(within(form).queryByRole("alert")).toBeNull();
    expect(within(form).getByText("Identity")).toBeTruthy();
    expect(slot.editable()).toBe(true);
  });
});

describe("the one form saves only what was changed (#4182)", () => {
  // Another editor renames the row's label after this one opened the form.
  it("leaves a system's label someone else changed, sending only the new type", async () => {
    const row = { id: uuidFor("ef-sys"), name: "huddle", label: "Huddle Room", standard: "huddle-room", system_type: "huddle", location: "huddle-room", location_id: uuidFor("ef-room"), actions: ["update"] };
    const types = [{ id: uuidFor("st"), name: "huddle", label: "Huddle" }, { id: uuidFor("st2"), name: "lecture", label: "Lecture" }];
    const { slot, server } = await mountHost("system", uuidFor("ef-sys"), "page", owner, ["update"], {
      "/system-types": { system_types: types },
      "PATCH /systems/{name}": {},
    });
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const type = (await within(form).findByRole("combobox", { name: /type/i })) as HTMLSelectElement;
    await server.settle();
    server.set("/systems", { systems: [{ ...row, label: "Theirs" }] });
    refetch();
    await server.settle();
    fireEvent.change(type, { target: { value: "lecture" } });
    await slot().save();
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ system_type_id: "lecture" }]);
  });

  it.each(["system", "location"] as const)("sends nothing for a %s nobody changed", async (kind) => {
    const { slot, server } = await mountHost(kind, uuidFor(kind === "system" ? "ef-sys" : "ef-room"), "page");
    await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    await server.settle();
    await slot().save();
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH")).toEqual([]);
    expect(calls).toEqual([]);
  });
});


describe("a save that lands in part (#4182)", () => {
  // The label is written, then the move is refused: putting the label back is a change again.
  it("sends a label put back after a refused move", async () => {
    const locations = await import("../lib/locations");
    const bodies: unknown[] = [];
    vi.mocked(locations.updateLocation).mockImplementation(async (_id, body) => { bodies.push(body); return {} as never; });
    vi.mocked(locations.moveLocation).mockRejectedValueOnce(new Error("refused"));
    const { slot } = await mount("location", uuidFor("ef-room"));
    const form = await screen.findByTestId("entity-form");
    slot().begin();
    flush();
    const par = await within(form).findByLabelText("Parent");
    await waitFor(() => expect(treeValue(par)).toBe("West Building"));
    await pickTree(par, "Headquarters");
    const label = within(form).getByLabelText("Label");
    fireEvent.input(label, { target: { value: "B" } });
    await slot().save().catch(() => {});
    fireEvent.input(label, { target: { value: "Huddle Room" } });
    await slot().save();
    expect(bodies).toEqual([{ label: "B" }, { label: "Huddle Room" }]);
  });
});

describe("a save that is refused part way (#4184)", () => {
  const ID = uuidFor("rs-comp");
  type Row = { name: string; label: string; taken: Set<string>; refuseLabel: boolean; loseRename: boolean; loseLabel: boolean; down: boolean };

  // A component the fake server keeps: what it accepts, the next read shows.
  async function face(over: Partial<Row> = {}) {
    const row: Row = { name: "mic", label: "Before", taken: new Set(["spare"]), refuseLabel: false, loseRename: false, loseLabel: false, down: false, ...over };
    const conflict = (detail: string) => reply({ title: "Conflict", status: 409, detail }, 409);
    const server = serve({
      ...panels,
      "/auth/me": owner,
      "/components": () => {
        if (row.down) throw new TypeError("network error");
        return { components: [{ id: ID, name: row.name, label: row.label, product: "generic-device", actions: ["create", "update", "delete"] }] };
      },
      "/components/{name}/memberships": { memberships: [] },
      "/systems": { systems: [] },
      "/locations": { locations: [] },
      "/products": { products: [] },
      "/tags": { tags: [] },
      "PATCH /components/{name}": (req: Req) => {
        if (row.refuseLabel) return conflict("that label is taken");
        row.label = (req.body as { label: string }).label;
        if (row.loseLabel) {
          // Stored, the answer lost, and the network gone for the read too.
          row.loseLabel = false;
          row.down = true;
          throw new TypeError("network error");
        }
        return {};
      },
      "POST /components/{name}:rename": (req: Req) => {
        const to = (req.body as { name: string }).name;
        if (row.taken.has(to)) return conflict("component name already exists");
        row.name = to;
        if (row.loseRename) {
          row.loseRename = false;
          throw new TypeError("network error");
        }
        return {};
      },
    });
    window.history.pushState({}, "", "/x");
    let slot!: BladeEdit;
    render(() => {
      slot = createEditSlot();
      return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind="component" id={ID} slot={slot} host="page" /></SignedIn></BladesContext>;
    });
    await server.settle();
    const form = await screen.findByTestId("entity-form");
    slot.begin();
    flush();
    const type = (field: "name" | "label", value: string) =>
      fireEvent.input(field === "label" ? within(form).getByLabelText("Label") : within(form).getByDisplayValue(typed), { target: { value } });
    let typed = row.name;
    const rename = (value: string) => { type("name", value); typed = value; };
    const save = async () => {
      await slot.save().catch(() => {});
      await server.settle();
    };
    const writes = () => server.calls.filter((c) => c.method !== "GET").map((c) => `${c.method} ${JSON.stringify(c.body)}`);
    return { row, server, slot: () => slot, rename, relabel: (v: string) => type("label", v), save, writes };
  }

  for (const [what, typeBack] of [["name", "mic"], ["label", "Before"]] as const) {
    it(`sends the old ${what} typed back after a lost answer the page could not read past`, async () => {
      const f = await face({ loseLabel: true });
      f.rename("desk-mic");
      f.relabel("After");
      await f.save();
      f.row.down = false;
      if (what === "name") f.rename(typeBack);
      else f.relabel(typeBack);
      await f.save();
      expect(f.row[what]).toBe(typeBack);
    });
  }

  for (const [what, typeBack] of [["name", "mic"], ["label", "Before"]] as const) {
    it(`sends the old ${what} once the network returns, after two Saves that got nowhere (#4184)`, async () => {
      const f = await face({ loseLabel: true });
      f.rename("desk-mic");
      f.relabel("After");
      await f.save();
      if (what === "name") f.rename(typeBack);
      else f.relabel(typeBack);
      await f.save();
      expect(f.slot().editing()).toBe(true);
      f.row.down = false;
      await f.save();
      expect(f.row[what]).toBe(typeBack);
    });
  }

  it("leaves the label as it was when the rename is refused", async () => {
    const f = await face();
    f.relabel("After");
    f.rename("spare");
    await f.save();
    expect(f.writes()).toEqual(['POST {"name":"spare"}']);
    expect(f.row.label).toBe("Before");
    expect(f.slot().saveError()).toBe("component name already exists");
    f.slot().cancel();
    expect(f.row.label).toBe("Before");
  });

  it("says the name was saved when the label is then refused, and sends only the label next", async () => {
    const f = await face({ refuseLabel: true });
    f.relabel("After");
    f.rename("desk-mic");
    await f.save();
    expect(f.slot().saveError()).toBe("Saved the new name, but the server refused the label: that label is taken");
    f.row.refuseLabel = false;
    f.server.calls.length = 0;
    await f.save();
    expect(f.writes()).toEqual(['PATCH {"label":"After"}']);
    expect(f.slot().editing()).toBe(false);
  });

  it("does not rename again when the answer to the rename was lost", async () => {
    const f = await face({ loseRename: true });
    f.relabel("After");
    f.rename("desk-mic");
    await f.save();
    f.server.calls.length = 0;
    await f.save();
    expect(f.writes()).toEqual(['PATCH {"label":"After"}']);
    expect(f.slot().editing()).toBe(false);
  });

  it("renames back when the old name is typed again after a lost answer", async () => {
    const f = await face({ loseRename: true });
    f.rename("desk-mic");
    await f.save();
    f.rename("mic");
    await f.save();
    expect(f.row.name).toBe("mic");
  });

  // The properties panel saves before the form does, through the same Save.
  it("says the properties were saved when the rename is then refused", async () => {
    const f = await face();
    f.slot().onSave(async (step) => { await step(Promise.resolve()); });
    f.rename("spare");
    await f.save();
    expect(f.slot().saveError()).toBe("Saved the properties, but the server refused the new name: component name already exists");
  });
});

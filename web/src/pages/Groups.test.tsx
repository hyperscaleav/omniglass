import { revalidate as refetch } from "@solidjs/router";
import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Groups from "./Groups";
import { type Group, type GroupMapping, type GroupMember } from "../lib/groups";
import { type User } from "../lib/users";
import { useMe, type Me } from "../lib/auth";
import { Show } from "solid-js";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pageHeader } from "../lib/handover";
import { comeBack } from "../testing/tab";
import { tipOf } from "../testing/tip";
import { serve, reply, type Server, type Req } from "../testing/server";
import { held, PARTLY, shortSaveWait, toastTitles } from "../testing/slow_save";

// The Groups page is a config over the shared FlatList (rooted on group): a row per
// group opens the group blade (members drill into the member's user blade), and a
// fake server answers the directory and the per-group reads. `>` grants every permission.
const group: Group = { id: uuidFor("g-hd"), name: "help-desk", label: "Help Desk", description: "Support crew", member_count: 1, grant_count: 0 };
const members: GroupMember[] = [{ user_id: uuidFor("u-alice"), kind: "person", name: "alice" }];
const alice: User = { id: uuidFor("u-alice"), kind: "person", active: true, person: { username: "alice", email: "alice@example.com", label: "Alice Ng" }, grants: [], groups: [{ id: uuidFor("g-hd"), name: "Help Desk" }] };
const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

type State = { rows: Group[]; deleted: boolean };

// What the API answers: the directory, one group's detail, members, grants and
// mappings, the users and roles its pickers read, and the caller. A group the
// directory no longer holds is a 404, as the real server says.
function api(state: State, opts: { members?: GroupMember[]; mappings?: GroupMapping[]; sso?: string[] }) {
  return serve({
    "/auth/me": me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: opts.sso ?? ["default"] },
    "/user-groups": () => ({ groups: state.rows }),
    "/user-groups/{group}": (req: Req) => state.rows.find((g) => g.id === req.params.group) ?? reply({ title: "not found" }, 404),
    "/user-groups/{group}/members": { members: opts.members ?? members },
    "/user-groups/{group}/grants": { grants: [] },
    "/user-groups/{group}/idp-mappings": { mappings: opts.mappings ?? [] },
    "/users": { users: [alice] },
    "/users/{id}": alice, // the drilled user blade fetches getUser by id
    "/users/{id}/sessions": { sessions: [] },
    "/users/{id}/identity-links": { links: [] },
    "/roles": { roles: [], permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  });
}

// The app mounts a page once the caller is known (the route guard), and this
// page builds its New button from the caller when it mounts.
function Known() {
  const who = useMe();
  return <Show when={who.data}><Groups /></Show>;
}

let current: Server;

async function mount(opts: { members?: GroupMember[]; mappings?: GroupMapping[]; rows?: Group[]; sso?: string[] } = {}) {
  const state: State = { rows: opts.rows ?? [group], deleted: false };
  const server = (current = api(state, opts));
  const r = render(() => <Known />);
  await server.settle();
  return { ...r, server, state };
}

const asides = () => document.querySelectorAll("aside[data-blade]");

describe("Groups page", () => {
  it("renders a directory row per group with its member and grant counts", async () => {
    await mount();
    expect(screen.getByText("Help Desk")).toBeTruthy();
    expect(screen.getByText("help-desk")).toBeTruthy(); // the name beneath the label
    expect(screen.getByText("Support crew")).toBeTruthy();
  });

  it("leaves out the member count, not a dash, when the members could not load (#4398)", async () => {
    const { server } = await mount();
    server.set("/user-groups/{group}/members", () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500));
    fireEvent.click(screen.getByText("Help Desk"));
    await server.settle();
    const blade = asides()[0] as HTMLElement;
    expect(blade.textContent).toContain("the database is down");
    expect(blade.textContent).not.toContain("\u2014");
  });

  it("says a group's grants could not load, not that it has none (#4398)", async () => {
    const { server } = await mount();
    server.set("/user-groups/{group}/grants", () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500));
    fireEvent.click(screen.getByText("Help Desk"));
    await server.settle();
    const blade = asides()[0] as HTMLElement;
    expect(blade.textContent).toContain("Could not load grants: the database is down");
    expect(blade.textContent).not.toContain("No grants yet");
    server.set("/user-groups/{group}/grants", { grants: [] });
    fireEvent.click(within(blade).getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(blade.textContent).toContain("No grants yet");
    expect(blade.textContent).not.toContain("Could not load");
  });

  it("says nothing about a group's members or provider groups before they are read (#4398)", async () => {
    const { server } = await mount();
    const never = () => new Promise<never>(() => {});
    server.set("/user-groups/{group}/members", never);
    server.set("/user-groups/{group}/idp-mappings", never);
    fireEvent.click(screen.getByText("Help Desk"));
    await waitFor(() => expect(asides()[0]?.textContent).toContain("Identity provider groups"));
    const blade = asides()[0] as HTMLElement;
    expect(blade.textContent).not.toContain("No members yet");
    expect(blade.textContent).not.toContain("No identity provider group");
    expect(blade.textContent).not.toContain("Members0");
  });

  it("shows a group's name once when it carries no label", async () => {
    await mount({ rows: [{ id: uuidFor("g-bare"), name: "night-ops" } as Group] });
    // The label IS the name, so rendering it twice would be noise.
    expect(screen.getAllByText("night-ops")).toHaveLength(1);
  });

  it("says a group with no grants passes nothing to its members, not that a user can sign in", async () => {
    window.history.pushState({}, "", "/?open=help-desk");
    try {
      await mount();
      const b = await waitFor(() => {
        const el = asides()[0];
        if (!el) throw new Error("no blade yet");
        return el as HTMLElement;
      });
      expect(await within(b).findByText("No grants yet. Members of this group inherit nothing from it.")).toBeTruthy();
      expect(within(b).queryByText(/This user can sign in/)).toBeNull();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("opens the group a link names by its name, so a target's group link lands on the drawer", async () => {
    window.history.pushState({}, "", "/?open=help-desk");
    try {
      await mount();
      const b = await waitFor(() => {
        const el = asides()[0];
        if (!el) throw new Error("no blade yet");
        return el as HTMLElement;
      });
      expect(within(b).getByText("Delete user group")).toBeTruthy();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("opens read-only with a footer bar; Delete is always there, Edit reveals the member controls", async () => {
    await mount();
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // Read mode footer: Delete is always available (not gated by edit); Edit present;
    // but the body has no member Remove and no Save yet.
    expect(within(blade).getByText("Delete user group")).toBeTruthy();
    expect(within(blade).getByLabelText("Edit")).toBeTruthy();
    expect(within(blade).queryByLabelText("Remove")).toBeNull();
    expect(within(blade).queryByText("Save")).toBeNull();
    // Edit reveals the member controls and swaps the right cluster to Cancel / Save.
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByText("Save")).toBeTruthy();
    expect(within(blade).getByText("Cancel")).toBeTruthy();
    expect(within(blade).getAllByLabelText("Remove").length).toBeGreaterThan(0);
    expect(within(blade).getByText("Delete user group")).toBeTruthy(); // still there in edit
  });

  it("stages a member removal in edit mode and Cancel reverts it", async () => {
    await mount();
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByText("alice")).toBeTruthy();
    // Staging a removal drops the member from the effective list (not yet committed).
    fireEvent.click(within(blade).getAllByLabelText("Remove")[0]);
    expect(within(blade).queryByText("alice")).toBeNull();
    // Cancel reverts the staging and returns to read mode (Save gone, member back).
    fireEvent.click(within(blade).getByText("Cancel"));
    expect(within(blade).getByText("alice")).toBeTruthy();
    expect(within(blade).queryByText("Save")).toBeNull();
  });

  it("deleting a group closes the blade and does not refetch the dead detail", async () => {
    // The DELETE 204s and the directory refetch returns an empty list; a GET of the
    // deleted group's own detail 404s (as the real server would). The blade must
    // close, and the dead detail query must not be refetched (an orphan 404).
    answerConfirms(true);
    const { server, state } = await mount();
    let detailRefetched = false;
    server.set(`DELETE /user-groups/{group}`, () => {
      state.deleted = true;
      state.rows = [];
      return reply(null, 204);
    });
    server.set("/user-groups/{group}", (req: Req) => {
      if (state.deleted) detailRefetched = true;
      return state.rows.find((g) => g.id === req.params.group) ?? reply({ title: "not found" }, 404);
    });
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByText("Delete user group"));
    await waitFor(() => expect(asides().length).toBe(0));
    expect(detailRefetched).toBe(false);
  });

  it("disables Create and shows an inline error for an invalid group name", async () => {
    await mount();
    fireEvent.click(screen.getByText("New user group"));
    const name = (await screen.findByPlaceholderText("field-crew")) as HTMLInputElement;
    const createBtn = () => screen.getByText("Create user group").closest("button") as HTMLButtonElement;
    fireEvent.input(name, { target: { value: "Field Crew" } }); // caps + space
    expect(screen.getByText(/space|capital/i)).toBeTruthy();
    expect(createBtn().disabled).toBe(true);
    fireEvent.input(name, { target: { value: "field-crew" } });
    expect(screen.queryByText(/space|capital/i)).toBeNull();
    expect(createBtn().disabled).toBe(false);
  });

  it("opens a newly created group straight in edit mode to add members and grants", async () => {
    const created: Group = { id: uuidFor("g-new"), name: "field-crew", label: "Field Crew", description: "" };
    const { server, state } = await mount();
    server.set("POST /user-groups", () => {
      state.rows = [created];
      return reply(created, 201);
    });
    fireEvent.click(screen.getByText("New user group"));
    const name = (await screen.findByPlaceholderText("field-crew")) as HTMLInputElement;
    fireEvent.input(name, { target: { value: "field-crew" } });
    fireEvent.click(screen.getByText("Create user group"));
    // The new group's blade opens already in edit mode: Save / Cancel and the
    // edit-only member add control are present without clicking Edit.
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(await within(blade).findByText("Save")).toBeTruthy();
    expect(within(blade).getByText("Cancel")).toBeTruthy();
    expect(within(blade).getByText("Add a member...")).toBeTruthy(); // the member add picker (edit-only)
  });

  it("drills from a group member to a user blade nested over the group (group -> user)", async () => {
    await mount();
    fireEvent.click(screen.getByText("Help Desk")); // open the group blade
    await current.settle();
    const groupBlade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // The member renders in the group blade; clicking it opens the user blade over it.
    fireEvent.click(within(groupBlade).getByText("alice"));
    await current.settle();
    await waitFor(() => expect(asides().length).toBe(2));
  });

  it("makes the user blade terminal (its groups do not drill back) so depth stays bounded", async () => {
    await mount();
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    await waitFor(() => expect(asides().length).toBe(1));
    fireEvent.click(within(asides()[0] as HTMLElement).getByText("alice"));
    await current.settle();
    await waitFor(() => expect(asides().length).toBe(2));
    // The user blade (group is the root) shows the user's groups read-only: clicking
    // one does not open a third blade.
    const userBlade = asides()[1] as HTMLElement;
    fireEvent.click(within(userBlade).getByText("Help Desk"));
    expect(asides().length).toBe(2);
  });
});

// Identity provider groups (#2363): the roster says which members single
// sign-on brought, and the mapping editor stages claim values beside the
// members, applied on Save.
describe("Groups identity provider mappings", () => {
  const issuer = "https://login.example.com/tenant";
  const openBlade = async () => {
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    return waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
  };

  it("marks a member single sign-on brought, naming the provider's host", async () => {
    await mount({ members: [...members, { user_id: uuidFor("u-bob"), kind: "person", name: "bob", source: "idp", issuer }] });
    const blade = await openBlade();
    expect(within(blade).getByText("from SSO (login.example.com)")).toBeTruthy();
    expect(within(blade).getAllByText(/^from SSO/)).toHaveLength(1); // alice is local
  });

  it("lists the mapped claim values and stages a new one, posted on Save", async () => {
    const { server } = await mount({ mappings: [{ id: uuidFor("m-av"), group_id: group.id, issuer, claim_value: "av-support" }] });
    server.set(`POST /user-groups/{group}/idp-mappings`, reply({ id: uuidFor("m-new"), group_id: group.id, group: group.name, issuer, claim_value: "night-ops", created_at: "2026-11-23T00:00:00Z" }, 201));
    const posted = () => server.callsTo("POST", `/user-groups/${group.id}/idp-mappings`).map((c) => c.body);
    const blade = await openBlade();
    expect(within(blade).getByText("av-support")).toBeTruthy();
    expect(within(blade).queryByPlaceholderText(/groups claim value/)).toBeNull(); // edit-only
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const entry = within(blade).getByPlaceholderText(/groups claim value/) as HTMLInputElement;
    fireEvent.input(entry, { target: { value: "night-ops" } });
    fireEvent.keyDown(entry, { key: "Enter" });
    expect(within(blade).getByText("night-ops")).toBeTruthy();
    expect(posted()).toHaveLength(0); // staged, not sent
    fireEvent.click(within(blade).getByText("Save"));
    await waitFor(() => expect(posted()).toEqual([{ claim_value: "night-ops" }]));
  });

  // The server refuses a mapping it cannot name a provider for (#4477).
  it("offers no provider group to add when single sign-on is not set up, and says why", async () => {
    const { server } = await mount({ sso: [], mappings: [{ id: uuidFor("m-av"), group_id: group.id, issuer, claim_value: "av-support" }] });
    server.set("DELETE /user-groups/{group}/idp-mappings/{mappingId}", reply(null, 204));
    const blade = await openBlade();
    expect(within(blade).queryByLabelText("More about Identity provider groups")).toBeNull(); // edit-only
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await server.settle();
    expect(within(blade).queryByPlaceholderText(/groups claim value/)).toBeNull();
    expect(await tipOf(within(blade).getByLabelText("More about Identity provider groups"))).toContain("Single sign-on is not set up");
    // What is already mapped still shows, and can still be removed.
    const list = within(blade).getByText("av-support").closest("div") as HTMLElement;
    fireEvent.click(within(list).getByLabelText("Remove"));
    fireEvent.click(within(blade).getByText("Save"));
    await waitFor(() => expect(server.callsTo("DELETE", `/user-groups/${group.id}/idp-mappings/${uuidFor("m-av")}`)).toHaveLength(1));
  });

  // Sign-on can be set up while the console is open (#4477).
  it("offers the add once single sign-on has been set up, without a reload", async () => {
    const { server } = await mount({ sso: [] });
    const blade = await openBlade();
    server.set("/auth/status", { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] });
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await waitFor(() => expect(within(blade).getByPlaceholderText(/groups claim value/)).toBeTruthy());
  });
});

// The create form leads with the label and derives the name from it, so an
// admin types "Field Crew" and never has to invent `field-crew`. These two prove
// the page is WIRED to lib/entities; the suppression rule itself (a hand-edited
// name stops following) is asserted in lib/entities.test.ts, because once a test
// types into an input its DOM value stops tracking the signal.
describe("Groups create identity", () => {
  const openCreate = async () => {
    await mount();
    fireEvent.click(screen.getByText("New user group"));
    const display = (await screen.findByPlaceholderText("Field Crew")) as HTMLInputElement;
    return { display, name: screen.getByPlaceholderText("field-crew") as HTMLInputElement };
  };

  it("derives the name as the label is typed", async () => {
    const { display, name } = await openCreate();
    fireEvent.input(display, { target: { value: "Field Crew" } });
    await waitFor(() => expect(name.value).toBe("field-crew"));
  });

  it("stops advertising the name as derived once it is edited by hand", async () => {
    const { display, name } = await openCreate();
    fireEvent.input(display, { target: { value: "Field Crew" } });
    await waitFor(() => expect(name.value).toBe("field-crew"));

    fireEvent.input(name, { target: { value: "crew-west" } });
    expect(screen.getByText(/Globally unique address/)).toBeTruthy();
    expect(screen.queryByText(/Derived from the label/)).toBeNull();
  });
});

// The blade's edit mode composes with its id deep link (#762): ?g=<id>&edit=1
// opens the group's blade already editing, which is also how the create flow
// hands off (the one-shot openGroupInEdit signal is gone).
describe("edit as a URL fact", () => {
  afterEach(() => window.history.pushState({}, "", "/"));

  it("opens the group's blade in edit when the URL carries ?g=<id>&edit=1", async () => {
    window.history.pushState({}, "", `/?g=${uuidFor("g-hd")}&edit=1`);
    await mount();
    // The blade footer's edit pair is the witness: Save renders only in edit mode.
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
  });

  // The edit request belongs to the panel it was made for (#4241).
  it("opens a group to read after one opened from a ?edit=1 link was closed", async () => {
    window.history.pushState({}, "", `/?open=${uuidFor("g-hd")}&edit=1`);
    const { server } = await mount();
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
    fireEvent.click(within(asides()[0] as HTMLElement).getByRole("button", { name: "Close" }));
    await server.settle();
    await waitFor(() => expect(asides().length).toBe(0));
    expect(window.location.search).toBe("");
    fireEvent.click(screen.getByText("Help Desk"));
    await server.settle();
    await waitFor(() => expect(asides().length).toBe(1));
    await server.settle();
    expect(within(asides()[0] as HTMLElement).queryByRole("button", { name: "Save" })).toBeNull();
  });
});

// The page wears the nav header, and an empty directory teaches what a group is for
// and offers the create action (#2447), as Inbox and Subscriptions do.
describe("Groups page chrome (#2447)", () => {
  it("wears the Page header with the nav hint", async () => {
    await mount();
    expect(pageHeader()?.title).toBe("User groups");
    expect(pageHeader()?.hint).toContain("membership and the grants members inherit");
  });

  it("an empty directory says what a group is for and offers New user group", async () => {
    await mount({ rows: [] });
    const empty = await screen.findByTestId("list-empty");
    expect(empty.textContent).toMatch(/grants/i);
    fireEvent.click(within(empty).getByRole("button", { name: /New user group/ }));
    expect(await screen.findByRole("dialog")).toBeTruthy();
  });
});

describe("saving a group (#4182, #4183)", () => {
  async function editing() {
    const f = await mount();
    fireEvent.click(screen.getByText("Help Desk"));
    const blade = await waitFor(() => {
      const el = asides()[0] as HTMLElement | undefined;
      if (!el) throw new Error("no blade yet");
      return el;
    });
    await f.server.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await f.server.settle();
    const save = async () => {
      fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
      await f.server.settle();
    };
    const sent = () => f.server.calls.filter((c) => c.method === "PATCH").map((c) => c.body);
    return { ...f, blade, save, sent };
  }

  it.each([
    ["label", "Help Desk"],
    ["description", "Support crew"],
  ])("sends an emptied %s as emptied", async (field, was) => {
    const f = await editing();
    f.server.set("PATCH /user-groups/{group}", group);
    fireEvent.input(within(f.blade).getByDisplayValue(was), { target: { value: "" } });
    await f.save();
    expect(f.sent()).toEqual([{ [field]: "" }]);
  });

  it("sends no label when only someone else changed it (#4202)", async () => {
    const f = await editing();
    f.state.rows = [{ ...group, label: "New from B" }];
    refetch();
    await f.server.settle();
    await f.save();
    expect(f.sent()).toEqual([]);
  });

  it("leaves what someone else changed", async () => {
    const f = await editing();
    f.server.set("PATCH /user-groups/{group}", group);
    f.state.rows = [{ ...group, description: "theirs" }];
    refetch();
    await f.server.settle();
    fireEvent.input(within(f.blade).getByDisplayValue("Help Desk"), { target: { value: "Mine" } });
    await f.save();
    expect(f.sent()).toEqual([{ label: "Mine" }]);
  });
});

describe("a group save that lands in part (#4182)", () => {
  it("sends a label put back after a refused member change", async () => {
    const { server } = await mount();
    server.set("PATCH /user-groups/{group}", group);
    server.set("DELETE /user-groups/{group}/members/{principal}", () => reply({ detail: "refused" }, 409));
    fireEvent.click(screen.getByText("Help Desk"));
    const blade = await waitFor(() => {
      const el = asides()[0] as HTMLElement | undefined;
      if (!el) throw new Error("no blade yet");
      return el;
    });
    await server.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await server.settle();
    fireEvent.click(within(blade).getAllByLabelText("Remove")[0]);
    const label = within(blade).getByDisplayValue("Help Desk");
    const save = async () => {
      fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
      await server.settle();
    };
    fireEvent.input(label, { target: { value: "B" } });
    await save();
    fireEvent.input(label, { target: { value: "Help Desk" } });
    await save();
    expect(server.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ label: "B" }, { label: "Help Desk" }]);
  });
});

// What an admin has staged on a group is theirs until Save or Cancel (#4192):
// its grants, its members and its identity provider groups alike.
describe("staged changes to a group and a tab switch", () => {
  afterEach(() => window.history.pushState({}, "", "/"));
  const issuer = "https://login.example.com/tenant";
  const roles = [{ id: uuidFor("r-viewer"), name: "viewer", label: "Viewer", permissions: [] }, { id: uuidFor("r-operator"), name: "operator", label: "Operator", permissions: [] }];
  const viewer = { id: uuidFor("g-v"), role: "viewer", scope_kind: "all" };
  const operator = { id: uuidFor("g-o"), role: "operator", scope_kind: "all" };
  const mapping = (id: string, claim_value: string): GroupMapping => ({ id: uuidFor(id), group_id: group.id, issuer, claim_value });
  const at = `/user-groups/${group.id}`;

  async function edit(first: { grants?: unknown[]; mappings?: GroupMapping[]; members?: GroupMember[] } = {}) {
    window.history.pushState({}, "", `/?g=${group.id}&edit=1`);
    const { server } = await mount({ mappings: first.mappings, members: first.members });
    server.set("/roles", { roles, permission_universe: [] });
    server.set("/user-groups/{group}/grants", { grants: first.grants ?? [] });
    server.set("POST /user-groups/{group}/grants", reply(operator, 201));
    server.set("DELETE /user-groups/{group}/grants/{grant}", () => reply(null, 204));
    server.set("POST /user-groups/{group}/members", () => reply(null, 204));
    server.set("DELETE /user-groups/{group}/members/{user}", () => reply(null, 204));
    server.set("POST /user-groups/{group}/idp-mappings", (req: Req) => reply(mapping("m-new", (req.body as { claim_value: string }).claim_value), 201));
    server.set("DELETE /user-groups/{group}/idp-mappings/{id}", () => reply(null, 204));
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
    await comeBack(server); // the roles and grants above
    return server;
  }
  const writes = (server: Server) => server.calls.filter((c) => c.method !== "GET").map((c) => `${c.method} ${c.path.replace(at, "")} ${JSON.stringify(c.body ?? null)}`);
  const save = async (server: Server) => {
    fireEvent.click(screen.getByText("Save"));
    await server.settle();
    await waitFor(() => expect(screen.queryByText("Save")).toBeNull());
  };
  const stageOperator = () => {
    const box = screen.getByRole("combobox", { name: "Add a grant" });
    for (const v of ["operator", "all"]) {
      fireEvent.input(box, { target: { value: v } });
      fireEvent.keyDown(box, { key: "Enter" });
    }
  };
  const row = (name: string) => screen.getByText(name).closest("div")!;
  const map = (value: string) => {
    const entry = screen.getByPlaceholderText(/groups claim value/);
    fireEvent.input(entry, { target: { value } });
    fireEvent.keyDown(entry, { key: "Enter" });
  };

  it("saves a staged grant after a tab switch, with nobody else changing anything", async () => {
    const server = await edit();
    stageOperator();
    await comeBack(server);
    expect(screen.getByLabelText("Remove staged operator @ all")).toBeTruthy();
    await save(server);
    expect(writes(server)).toEqual([`POST /grants {"role":"${uuidFor("r-operator")}","scope_kind":"all"}`]);
  });

  it("takes a grant away after a tab switch, though someone else added one", async () => {
    const server = await edit({ grants: [operator] });
    fireEvent.click(screen.getByLabelText("Remove operator @ all"));
    server.set("/user-groups/{group}/grants", { grants: [operator, viewer] });
    await comeBack(server);
    await save(server);
    expect(writes(server)).toEqual([`DELETE /grants/${operator.id} null`]);
  });

  it("does not map an identity provider group twice when someone else mapped it", async () => {
    const server = await edit();
    map("av-support");
    map("night-ops");
    server.set("/user-groups/{group}/idp-mappings", { mappings: [mapping("m-av", "av-support")] });
    await comeBack(server);
    expect(screen.getAllByText("av-support")).toHaveLength(1);
    await save(server);
    expect(writes(server)).toEqual([`POST /idp-mappings {"claim_value":"night-ops"}`]);
  });

  it("does not unmap an identity provider group that is already gone, and unmaps one given back", async () => {
    const server = await edit({ mappings: [mapping("m-av", "av-support"), mapping("m-no", "night-ops")] });
    fireEvent.click(within(row("av-support")).getByLabelText("Remove"));
    fireEvent.click(within(row("night-ops")).getByLabelText("Remove"));
    server.set("/user-groups/{group}/idp-mappings", { mappings: [mapping("m-no-2", "night-ops")] });
    await comeBack(server);
    expect(screen.queryByText("night-ops")).toBeNull();
    await save(server);
    expect(writes(server)).toEqual([`DELETE /idp-mappings/${uuidFor("m-no-2")} null`]);
  });

  // One claim value may be mapped under two providers, after a change of provider.
  const elsewhere = { ...mapping("m-old", "av-support"), issuer: "https://old.example.com" };

  it("unmaps the same claim value of two providers in one save", async () => {
    const server = await edit({ mappings: [mapping("m-av", "av-support"), elsewhere] });
    fireEvent.click(within(screen.getAllByText("av-support")[0].closest("div")!).getByLabelText("Remove"));
    fireEvent.click(within(row("av-support")).getByLabelText("Remove"));
    expect(screen.queryByText("av-support")).toBeNull();
    await save(server);
    expect(writes(server)).toEqual([`DELETE /idp-mappings/${uuidFor("m-av")} null`, `DELETE /idp-mappings/${uuidFor("m-old")} null`]);
  });

  it("leaves the other provider's mapping when the one to remove is already gone", async () => {
    const server = await edit({ mappings: [elsewhere, mapping("m-av", "av-support")] });
    fireEvent.click(within(screen.getAllByText("av-support")[0].closest("div")!).getByLabelText("Remove"));
    server.set("/user-groups/{group}/idp-mappings", { mappings: [mapping("m-av", "av-support")] });
    await comeBack(server);
    expect(screen.getAllByText("av-support")).toHaveLength(1);
    await save(server);
    expect(writes(server)).toEqual([]);
  });

  it("shows a staged member once when someone else added them, and does not add them twice", async () => {
    const server = await edit({ members: [] });
    fireEvent.change(screen.getByText("Add a member...").closest("select")!, { target: { value: alice.id } });
    fireEvent.click(screen.getAllByText("Add")[0]);
    server.set("/user-groups/{group}/members", { members });
    await comeBack(server);
    expect(document.querySelectorAll("aside[data-blade]")[0].textContent!.match(/alice/g)).toHaveLength(1);
    await save(server);
    expect(writes(server)).toEqual([]);
  });

  // The box forgot the pick when its options were built again, while the page still
  // held it: Add then put in a person who was not shown.
  it("keeps showing the member who is picked but not added yet", async () => {
    const server = await edit({ members: [] });
    const picker = () => screen.getByText("Add a member...").closest("select")! as HTMLSelectElement;
    fireEvent.change(picker(), { target: { value: alice.id } });
    await comeBack(server);
    expect(picker().value).toBe(alice.id);
  });

  it("does not remove a member who is already gone", async () => {
    const server = await edit();
    fireEvent.click(within(row("alice")).getByLabelText("Remove"));
    server.set("/user-groups/{group}/members", { members: [] });
    await comeBack(server);
    await save(server);
    expect(writes(server)).toEqual([]);
  });
});

describe("a group save left before its end", () => {
  shortSaveWait();

  it("says part was saved when the last of it is refused", async () => {
    const h = held();
    const { server } = await mount();
    server.set("PATCH /user-groups/{group}", () => ({ ...group, label: "Crew" }));
    server.set("POST /user-groups/{group}/idp-mappings", h.route);
    fireEvent.click(screen.getByText("Help Desk"));
    await current.settle();
    const b = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(b).getByLabelText("Edit"));
    fireEvent.input(await within(b).findByPlaceholderText("Field Crew"), { target: { value: "Crew" } });
    const claim = within(b).getByPlaceholderText(/groups claim value/);
    fireEvent.input(claim, { target: { value: "av-support" } });
    fireEvent.keyDown(claim, { key: "Enter" });
    fireEvent.click(within(b).getByText("Save"));
    await screen.findByText(/Still saving/);
    fireEvent.click(within(b).getByRole("button", { name: "Close" }));
    h.answer(reply({ title: "Conflict", status: 409, detail: "claim taken" }, 409));
    await waitFor(() => expect(toastTitles()).toEqual([PARTLY]));
  });
});

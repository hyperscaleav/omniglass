import { revalidate as refetch } from "@solidjs/router";
import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Users from "./Users";
import { type User } from "../lib/users";
import { useMe, type Me } from "../lib/auth";
import { Show } from "solid-js";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { comeBack } from "../testing/tab";
import { serve, reply, type Server, type Table, type Req } from "../testing/server";

// The Users page is a config over the shared FlatList: a directory row per
// user, a row opening the detail blade (facts, the groups it belongs to, grants,
// disable / enable, impersonate, and an inline edit), and a create Drawer. A fake
// server answers the directory and the per-user reads; `>` grants the caller every
// permission, so every gated affordance is present.
const seed: User[] = [
  { id: uuidFor("u-alice"), kind: "person", active: true, person: { username: "alice", email: "alice@example.com", label: "Alice Ng" }, grants: [{ id: uuidFor("g1"), role: "admin", scope_kind: "all" }], groups: [{ id: uuidFor("g-hd"), name: "Help Desk" }] },
  { id: uuidFor("u-svc"), kind: "machine", active: true, machine: { name: "ingest-bot" }, grants: [] },
  { id: "u-bob", kind: "person", active: false, person: { username: "bob" }, grants: [] },
];

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

// Alice's single sign-on links (#2362); the others have none.
const aliceLinks = [
  { id: uuidFor("l1"), identifier: "https://login.example.com|alice-sub", issuer: "https://login.example.com", subject: "alice-sub", linked_by: "root", self: false, created_at: "2026-11-20T10:00:00Z" },
];

type State = { list: User[]; archived: User[]; known: User[]; purged: boolean };

// The app mounts a page once the caller is known (the route guard), and this
// page builds its New button from the caller when it mounts.
function Known() {
  const who = useMe();
  return <Show when={who.data}><Users /></Show>;
}

let current: Server;

// The directory list (the show-archived flag picks which), and each user by id
// (the detail blade fetches getUser so it resolves even an archived user,
// hidden from the list), the grant builder's catalogs (empty is enough for the
// detail Drawer to render) and the group a user drills into.
async function mount(opts: { list?: User[]; archived?: User[]; me?: Me; over?: Table } = {}) {
  const list = opts.list ?? seed;
  const archived = opts.archived ?? [];
  const state: State = { list, archived, known: [...list, ...archived], purged: false };
  const server = (current = serve({
    "/auth/me": opts.me ?? me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/users": (req: Req) => ({ users: req.query.get("include_archived") === "true" ? state.archived : state.list }),
    "/users/{id}": (req: Req) => state.known.find((u) => u.id === req.params.id) ?? reply({ title: "not found" }, 404),
    "/users/{id}/identity-links": (req: Req) => ({ links: req.params.id === uuidFor("u-alice") ? aliceLinks : [] }),
    "/users/{id}/sessions": { sessions: [] },
    "/users/{id}/avatar": { image_base64: "SGVsbG8=" },
    "/roles": { roles: [], permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
    "/user-groups/{group}": { id: uuidFor("g-hd"), name: "help-desk", label: "Help Desk" },
    "/user-groups/{group}/members": { members: [] },
    "/user-groups/{group}/grants": { grants: [] },
    "/user-groups/{group}/idp-mappings": { mappings: [] },
    ...opts.over,
  }));
  // A Router wraps the page so its router hooks (the ?u= deep-link uses
  // useSearchParams) have a context; a catch-all route renders Users.
  const r = render(() => <Known />);
  await server.settle();
  return Object.assign(r, { server, state });
}

// Every test leaves the URL where it found it: the create flow and the edit deep
// link write search params now, and a stale ?u=<id>&edit=1 would bleed into the
// next test's blade opens.
afterEach(() => window.history.pushState({}, "", "/"));

describe("Users page", () => {
  it("names each open button by the name the row shows, not its id", async () => {
    await mount();
    expect(screen.getByRole("button", { name: "Open Alice Ng" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open ingest-bot" })).toBeTruthy(); // a machine user
    expect(screen.getByRole("button", { name: "Open bob" })).toBeTruthy(); // a person with no label
  });

  it("renders a directory row per user: name, username, kind, and grant count", async () => {
    const { getByText, getAllByText } = await mount();
    expect(getByText("Alice Ng")).toBeTruthy();
    expect(getByText("alice")).toBeTruthy(); // the username under the label
    expect(getByText("ingest-bot")).toBeTruthy(); // a machine user is shown by its name
    // Both a person and a machine badge render (capitalized via CSS): the kind reads
    // person or machine (ADR-2036), as the wire spells it.
    expect(getAllByText("person").length).toBeGreaterThan(0);
    expect(getByText("machine")).toBeTruthy();
    expect(getByText("inactive")).toBeTruthy(); // bob is disabled
  });

  it("shows the username once for a user who has no label", async () => {
    // bob's username is his whole identity, so printing it as both the primary
    // line and the line beneath said the same thing twice. The shared identity
    // cell suppresses the second line when the two are equal.
    await mount();
    expect(screen.getAllByText("bob")).toHaveLength(1);
  });

  it("renders an image thumbnail in the name cell for a user that has an avatar", async () => {
    // A user with human.has_avatar renders the image (lazily fetched as a data
    // URL) rather than the initials placeholder.
    const withPic: User = { id: "u-eve", kind: "person", active: true, person: { username: "eve", label: "Eve Stone", has_avatar: true }, grants: [] };
    await mount({ list: [withPic] });
    const img = (await screen.findByAltText("Eve Stone")) as HTMLImageElement;
    expect(img.src).toContain("data:image/jpeg;base64,SGVsbG8=");
  });

  it("renders initials (no image) in the name cell for a user without an avatar", async () => {
    const noPic: User = { id: "u-frank", kind: "person", active: true, person: { username: "frank", label: "Frank Lin" }, grants: [] };
    await mount({ list: [noPic] });
    expect(screen.getByText("FR")).toBeTruthy(); // initials fallback
    expect(screen.queryByAltText("Frank Lin")).toBeNull(); // no image
  });

  it("opens read-only, and the header pencil flips the profile to editable inputs and back", async () => {
    await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // Read mode: the profile is facts, and there is no editable username input or Save.
    expect(within(blade).getByText("Username")).toBeTruthy();
    expect(within(blade).getByText("alice@example.com")).toBeTruthy();
    expect(within(blade).queryByLabelText("Username")).toBeNull();
    expect(within(blade).queryByText("Save")).toBeNull();
    // The header pencil opens edit mode: the username input is seeded, Save appears.
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const input = (await within(blade).findByLabelText("Username")) as HTMLInputElement;
    expect(input.value).toBe("alice");
    expect(within(blade).getByText("Save")).toBeTruthy();
    expect(within(blade).getByText("Disable")).toBeTruthy(); // the destructive slot for a user
    // Cancel returns to read mode (input gone, pencil back).
    fireEvent.click(within(blade).getByText("Cancel"));
    expect(await within(blade).findByLabelText("Edit")).toBeTruthy();
    expect(within(blade).queryByLabelText("Username")).toBeNull();
  });

  it("lands on the new user's detail in edit mode after a successful create", async () => {
    // The create POST returns the new user; the create flow seeds its detail
    // cache and flags it to open in edit mode, so the blade opens on carol's seeded,
    // editable fields (add grants right away) rather than a read-only view.
    const carol: User = { id: "u-carol", kind: "person", active: true, person: { username: "carol", email: "carol@example.com", label: "Carol Diaz" }, grants: [] };
    const { state } = await mount({
      over: {
        "POST /users": () => {
          state.list = [...seed, carol];
          state.known = [...state.known, carol];
          return reply(carol, 201);
        },
      },
    });
    fireEvent.click(screen.getByText("New user"));
    const username = (await screen.findByLabelText("Username")) as HTMLInputElement;
    fireEvent.input(username, { target: { value: "carol" } });
    fireEvent.click(screen.getByText("Create user"));
    // The create Drawer gives way to carol's blade, already in edit mode: the Save
    // button is present and her email is a seeded input (not a read-only fact).
    await waitFor(() => expect(screen.queryByText("Create user")).toBeNull());
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    expect(await within(blade).findByText("Save")).toBeTruthy();
    expect((within(blade).getByLabelText("Email") as HTMLInputElement).value).toBe("carol@example.com");
  });

  it("drills from a user's group to a group blade nested over the user (user -> group)", async () => {
    await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    // The user blade lists the groups the user belongs to.
    const userBlade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // Click the group inside the blade (not the list badge behind it): a second
    // blade (the group) opens over the user.
    fireEvent.click(within(userBlade).getByText("Help Desk"));
    await waitFor(() => expect(document.querySelectorAll("aside[data-blade]").length).toBe(2));
  });

  it("presents the live lifecycle in the footer: Disable in the left slot, Archive in the kebab, no Purge", async () => {
    await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // Left slot: the reversible toggle.
    expect(within(blade).getByText("Disable")).toBeTruthy();
    // Kebab: the escalating soft delete, but not the hard delete (she is live).
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Archive")).toBeTruthy();
    expect(within(blade).queryByText("Purge")).toBeNull();
  });

  it("offers bulk Revoke all sessions / tokens in the kebab and posts to :revokeAll with the purpose", async () => {
    answerConfirms(true);
    const { server } = await mount({ over: { "POST /users/{id}/sessions:revokeAll": { revoked: 2 } } });
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // `>` grants user:revoke-session, so both bulk actions are in the kebab.
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Revoke all sessions")).toBeTruthy();
    expect(within(blade).getByText("Revoke all tokens")).toBeTruthy();

    // Clicking one confirms, then posts to :revokeAll with the chosen purpose.
    fireEvent.click(within(blade).getByText("Revoke all tokens"));
    const calls = () => server.callsTo("POST", `/users/${uuidFor("u-alice")}/sessions:revokeAll`);
    await waitFor(() => expect(calls().length).toBe(1));
    expect(calls()[0].body).toEqual({ purpose: "token" });
  });

  it("hides the revoke affordances on an owner target (see, not end) and says why", async () => {
    const owner: User = { id: "u-own", kind: "person", active: true, person: { username: "founder", label: "Fay Ounder" }, grants: [{ id: "g0", role: "owner", scope_kind: "all" }], groups: [] };
    // The owner's session list loads (an admin can see it); no revoke should be offered.
    await mount({
      list: [owner],
      over: { "/users/{id}/sessions": { sessions: [{ id: "s1", kind: "session", prefix: "abc123", created_at: "2026-07-13T00:00:00Z", expires_at: "2026-07-13T12:00:00Z", current: false }] } },
    });
    fireEvent.click(screen.getByText("Fay Ounder"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // The section explains the owner is see-only, the loaded session row carries no
    // Revoke button, and the kebab offers no bulk revoke-all.
    await within(blade).findByText(/cannot be revoked/i);
    expect(within(blade).queryByText("Revoke")).toBeNull();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).queryByText("Revoke all sessions")).toBeNull();
    expect(within(blade).queryByText("Revoke all tokens")).toBeNull();
  });

  it("an archived user (via Show archived) offers Restore in the slot and Purge in the kebab", async () => {
    const dana: User = { id: "u-dana", kind: "person", active: false, archived_at: "2026-01-01T00:00:00Z", person: { username: "dana", label: "Dana Vale" }, grants: [] };
    await mount({ list: [], archived: [dana] }); // the default directory hides her
    // She is hidden until "Show archived" is on.
    expect(screen.queryByText("Dana Vale")).toBeNull();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(await screen.findByText("Dana Vale"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // Left slot restores; the kebab offers the irreversible purge.
    expect(within(blade).getByText("Restore")).toBeTruthy();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Purge")).toBeTruthy();
  });

  it("archiving a user closes the blade", async () => {
    // Archive hides the user from the directory, so its blade closes (the account
    // still exists and is restorable, unlike a purge). The soft DELETE 204s and the refetch
    // returns the directory without her.
    answerConfirms(true);
    const { state } = await mount({
      over: {
        "DELETE /users/{id}": () => {
          state.list = [];
          return reply(null, 204);
        },
      },
    });
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Archive"));
    await waitFor(() => expect(document.querySelector("aside[data-blade]")).toBeNull());
  });

  it("purging an archived user closes the blade and does not refetch the dead detail", async () => {
    const dana: User = { id: "u-dana", kind: "person", active: false, archived_at: "2026-01-01T00:00:00Z", person: { username: "dana", label: "Dana Vale" }, grants: [] };
    // Confirm the purge; the POST 204s, the directory refetch returns an empty list,
    // and a GET of the purged user's own detail 404s (as the real server would).
    // The blade must close, and the now-dead detail query must not be refetched (an
    // orphan 404 that would keep the blade in a broken state).
    let detailRefetched = false;
    answerConfirms(true);
    const { state } = await mount({
      list: [],
      archived: [dana],
      over: {
        "POST /users/{id}:purge": () => {
          state.purged = true;
          state.archived = [];
          return reply(null, 204);
        },
        "/users/{id}": (req: Req) => {
          if (state.purged) detailRefetched = true;
          return state.known.find((u) => u.id === req.params.id) ?? reply({ title: "not found" }, 404);
        },
      },
    });
    fireEvent.click(screen.getByRole("checkbox")); // show archived
    fireEvent.click(await screen.findByText("Dana Vale"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Purge"));
    // The blade closes: no aside remains.
    await waitFor(() => expect(document.querySelector("aside[data-blade]")).toBeNull());
    // And the purged user's own detail query was not refetched (no orphan 404).
    expect(detailRefetched).toBe(false);
  });

  it("disables Create and shows an inline error for an invalid username", async () => {
    await mount();
    fireEvent.click(screen.getByText("New user"));
    const username = (await screen.findByLabelText("Username")) as HTMLInputElement;
    const createBtn = () => screen.getByText("Create user").closest("button") as HTMLButtonElement;
    // Capitals and spaces are refused inline: an error shows and Create is disabled.
    fireEvent.input(username, { target: { value: "Jordan Smith" } });
    expect(screen.getByText(/space|capital/i)).toBeTruthy();
    expect(createBtn().disabled).toBe(true);
    // A valid lowercase handle clears the error and enables Create.
    fireEvent.input(username, { target: { value: "jordan" } });
    expect(screen.queryByText(/space|capital/i)).toBeNull();
    expect(createBtn().disabled).toBe(false);
  });

  it("generates a strong initial password and enables Create; a weak one blocks it", async () => {
    await mount();
    fireEvent.click(screen.getByText("New user"));
    const username = (await screen.findByLabelText("Username")) as HTMLInputElement;
    fireEvent.input(username, { target: { value: "jordan" } });
    const pw = screen.getByLabelText("Initial password") as HTMLInputElement;
    const createBtn = () => screen.getByText("Create user").closest("button") as HTMLButtonElement;
    // A weak manual password: inline error (distinct from the helper text) + disabled Create.
    fireEvent.input(pw, { target: { value: "abc" } });
    expect(screen.getByText(/use at least/i)).toBeTruthy();
    expect(createBtn().disabled).toBe(true);
    // Generate fills a strong password, kept masked, clears the error, enables Create.
    fireEvent.click(screen.getByRole("button", { name: /generate/i }));
    expect(pw.value.length).toBeGreaterThanOrEqual(12);
    expect(pw.type).toBe("password");
    expect(screen.queryByText(/use at least/i)).toBeNull();
    expect(createBtn().disabled).toBe(false);
  });

  it("renders a server password-policy rejection inline under the field, not as a form alert", async () => {
    // A common password passes the inline length check but the server denylist refuses
    // it (422). The message should read like the other inline errors, under the field.
    await mount({ over: { "POST /users": reply({ detail: "password is too common; choose a less predictable one" }, 422) } });
    fireEvent.click(screen.getByText("New user"));
    fireEvent.input(await screen.findByLabelText("Username"), { target: { value: "commonpw" } });
    fireEvent.input(screen.getByLabelText("Initial password"), { target: { value: "administrator" } });
    fireEvent.click(screen.getByText("Create user"));
    // The policy message shows (inline), and there is no head-of-form alert carrying it.
    expect(await screen.findByText(/too common/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("disables the footer Save when an edited username is invalid", async () => {
    await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const username = (await within(blade).findByLabelText("Username")) as HTMLInputElement;
    const saveBtn = () => within(blade).getByText("Save").closest("button") as HTMLButtonElement;
    expect(saveBtn().disabled).toBe(false);
    fireEvent.input(username, { target: { value: "Alice Ng" } }); // caps + space
    expect(within(blade).getByText(/space|capital/i)).toBeTruthy();
    expect(saveBtn().disabled).toBe(true);
    fireEvent.input(username, { target: { value: "alice" } });
    expect(saveBtn().disabled).toBe(false);
  });

  it("does not offer Reset password on your own blade (use your profile)", async () => {
    const meAlice: Me = { user: { id: uuidFor("u-alice"), kind: "person" }, person: { username: "alice" }, permissions: [">"], grants: [] };
    await mount({ me: meAlice });
    fireEvent.click(screen.getByText("Alice Ng")); // alice is the signed-in user
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).queryByText("Reset password")).toBeNull();
  });

  // View as and Act as take user:impersonate over the whole fleet, and an owner
  // cannot be impersonated: the server's rules, so the kebab offers neither.
  it.each([
    ["an admin of the whole fleet, on a person", [">"], "Alice Ng", ["Archive", "View as", "Act as"]],
    ["someone without the permission over the whole fleet", ["user:read:admin"], "Alice Ng", ["Archive"]],
    ["an admin of the whole fleet, on an owner", [">"], "Fay Ounder", ["Archive"]],
  ])("offers View as and Act as only where they work: %s", async (_, fleet_permissions, name, want) => {
    const owner: User = { id: uuidFor("u-own"), kind: "person", active: true, person: { username: "founder", label: "Fay Ounder" }, grants: [{ id: "g0", role: "owner", scope_kind: "all" }], groups: [] };
    await mount({ list: [...seed, owner], me: { ...me, fleet_permissions } });
    fireEvent.click(screen.getByText(name));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(["Archive", "View as", "Act as"].filter((l) => within(blade).queryByText(l))).toEqual(want);
  });

  it("resets a user's password from the kebab and confirms", async () => {
    const { server } = await mount({ over: { "POST /users/{id}:resetPassword": reply(null, 204) } });
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    // Reset password is in the kebab; it opens an inline panel with its own field.
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Reset password"));
    fireEvent.click(within(blade).getByRole("button", { name: /generate/i }));
    fireEvent.click(within(blade).getByText("Set password"));
    await waitFor(() => expect(server.callsTo("POST", `/users/${uuidFor("u-alice")}:resetPassword`)).toHaveLength(1));
    expect(await within(blade).findByText(/password set/i)).toBeTruthy();
  });

  it("narrows the directory through the FilterBar (kind:machine keeps only the bot)", async () => {
    const { queryByText } = await mount();
    const input = screen.getByRole("combobox") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "kind:machine" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("ingest-bot")).toBeTruthy();
    expect(queryByText("Alice Ng")).toBeNull();
  });
});

// The create form's two identity fields are coupled: an operator types the person's
// name and the username follows, so the handle constraint stays out of their way.
// Hand-editing the username ends the coupling, because the handle they sign in with
// is not something a later relabel should quietly rewrite.
describe("Users create identity", () => {
  const fields = async () => {
    await mount();
    fireEvent.click(screen.getByText("New user"));
    const display = (await screen.findByLabelText("Label")) as HTMLInputElement;
    const username = screen.getByLabelText("Username") as HTMLInputElement;
    return { display, username };
  };

  it("derives the username from the label as it is typed", async () => {
    const { display, username } = await fields();
    fireEvent.input(display, { target: { value: "Jordan Rivera" } });
    await waitFor(() => expect(username.value).toBe("jordan-rivera"));
  });

  it("stops deriving once the username is edited by hand", async () => {
    const { display, username } = await fields();
    fireEvent.input(display, { target: { value: "Jordan Rivera" } });
    await waitFor(() => expect(username.value).toBe("jordan-rivera"));

    fireEvent.input(username, { target: { value: "jordan" } });
    fireEvent.input(display, { target: { value: "Jordan Rivera Jr" } });

    await waitFor(() => expect(display.value).toBe("Jordan Rivera Jr"));
    expect(username.value).toBe("jordan");
    // And the field stops advertising itself as derived, which is what the
    // operator actually sees.
    expect(screen.queryByText(/Derived from the label/)).toBeNull();
  });
});

// The blade's edit mode composes with its id deep link: ?u=<id>&edit=1 opens the
// user's blade already editing, which is also how the create flow hands off (the
// one-shot openUserInEdit signal is gone).
describe("edit as a URL fact", () => {
  afterEach(() => window.history.pushState({}, "", "/"));

  it("opens the user's blade in edit when the URL carries ?u=<id>&edit=1", async () => {
    window.history.pushState({}, "", `/?u=${uuidFor("u-alice")}&edit=1`);
    await mount();
    // The blade footer's edit pair is the witness: Save renders only in edit mode.
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
  });

  // The edit request belongs to the panel it was made for (#4241).
  const blade = () => document.querySelector<HTMLElement>("aside[data-blade]");
  const closers: [string, () => void][] = [
    ["Close", () => fireEvent.click(within(blade()!).getByRole("button", { name: "Close" }))],
    ["Escape", () => fireEvent.keyDown(window, { key: "Escape" })],
    ["a click outside", () => fireEvent.click(document.querySelector(".bg-black\\/45")!)],
  ];
  it.each(closers)("opens the next user to read after %s closed one that was being edited", async (_, close) => {
    window.history.pushState({}, "", `/?open=${uuidFor("u-alice")}&edit=1`);
    const { server } = await mount();
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
    close();
    await server.settle();
    await waitFor(() => expect(blade()).toBeNull());
    expect(window.location.search).toBe("");
    fireEvent.click(screen.getByText("ingest-bot"));
    await server.settle();
    await waitFor(() => expect(blade()).toBeTruthy());
    await server.settle();
    expect(within(blade()!).getByLabelText("Edit")).toBeTruthy();
    expect(within(blade()!).queryByRole("button", { name: "Save" })).toBeNull();
    expect(window.location.search).not.toContain("edit=1");
  });

  it.each([
    ["keeps edit mode when they choose to stay", false],
    ["drops it when they choose to discard", true],
  ])("asks before closing typed changes, and %s", async (_, discard) => {
    const address = `?open=${uuidFor("u-alice")}&edit=1`;
    window.history.pushState({}, "", `/${address}`);
    const { server } = await mount();
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
    fireEvent.input(within(blade()!).getByLabelText("Name"), { target: { value: "Mine" } });
    const asked = answerConfirms(discard);
    fireEvent.click(within(blade()!).getByRole("button", { name: "Close" }));
    await server.settle();
    expect(asked).toHaveBeenCalledWith("Discard your unsaved changes? What you typed is lost.");
    if (discard) {
      await waitFor(() => expect(blade()).toBeNull());
      expect(window.location.search).toBe("");
    } else {
      expect(window.location.search).toBe(address);
      expect(within(blade()!).getByRole("button", { name: "Save" })).toBeTruthy();
    }
  });

  it("drops a left over ?edit=1 when a row is opened", async () => {
    window.history.pushState({}, "", "/?edit=1");
    const { server } = await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    await server.settle();
    await waitFor(() => expect(blade()).toBeTruthy());
    await server.settle();
    expect(within(blade()!).queryByRole("button", { name: "Save" })).toBeNull();
    expect(window.location.search).toBe(`?open=${uuidFor("u-alice")}`);
  });

  it("lists a person's identity links and links a new one by iss|sub", async () => {
    const { server } = await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    expect(within(blade).getByText("Single sign-on")).toBeTruthy();
    expect(within(blade).getByText("alice-sub")).toBeTruthy();
    expect(within(blade).getByText(/Linked by root/)).toBeTruthy();
    server.set("POST /users/{id}/identity-links", reply({}, 201));
    fireEvent.input(within(blade).getByLabelText("Identity (iss|sub)"), { target: { value: "https://login.example.com|alice-2" } });
    fireEvent.click(within(blade).getByText("Link"));
    const posts = () => server.callsTo("POST", `/users/${uuidFor("u-alice")}/identity-links`);
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0].body).toEqual({ identifier: "https://login.example.com|alice-2" });
  });

  it("shows the refused sign-in log line as code, with no backticks", async () => {
    await mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const line = await screen.findByText("sso: sign-in refused");
    expect(line.tagName).toBe("CODE");
    expect(line.closest("p")?.textContent).not.toContain("`");
  });
});

describe("saving a user (#4182)", () => {
  it("sends no name when only someone else changed it (#4202)", async () => {
    const list = structuredClone(seed);
    await mount({ list, over: { "PATCH /users/{id}": {} } });
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector<HTMLElement>("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    list.find((u) => u.person?.username === "alice")!.person!.label = "New from B";
    refetch();
    await current.settle();
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await current.settle();
    expect(current.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });

  it("leaves what someone else changed", async () => {
    const list = structuredClone(seed);
    await mount({ list, over: { "PATCH /users/{id}": {} } });
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector<HTMLElement>("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    await current.settle();
    list.find((u) => u.person?.username === "alice")!.person!.email = "theirs@example.com";
    refetch();
    await current.settle();
    fireEvent.input(within(blade).getByLabelText("Name"), { target: { value: "Mine" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await current.settle();
    expect(current.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ label: "Mine" }]);
  });
});

// Access an admin has staged is theirs until Save or Cancel (#4192): switching
// browser tabs reads the user again, and Save then closed with nothing sent.
describe("staged access and a tab switch", () => {
  const alice = uuidFor("u-alice");
  const adminGrant = seed[0].grants![0];
  const roles = [{ id: uuidFor("r-viewer"), name: "viewer", label: "Viewer", permissions: [] }, { id: uuidFor("r-operator"), name: "operator", label: "Operator", permissions: [] }];

  // The server keeps alice's grants, so a grant sent is a grant stored.
  async function editAlice() {
    window.history.pushState({}, "", `/?u=${alice}&edit=1`);
    let grants: User["grants"] = [adminGrant];
    const store = (g: User["grants"]) => { grants = g; };
    const m = await mount({
      over: {
        "/roles": { roles, permission_universe: [] },
        "/users/{id}": (req: Req) => ({ ...seed.find((u) => u.id === req.params.id)!, grants }),
        "POST /users/{id}/grants": (req: Req) => {
          const b = req.body as { role: string };
          const g = { id: uuidFor(`g-${b.role}`), role: roles.find((r) => r.id === b.role)!.name, scope_kind: "all" };
          store([...grants, g]);
          return reply(g, 201);
        },
        "DELETE /users/{id}/grants/{grant}": (req: Req) => {
          store(grants.filter((g) => g.id !== req.params.grant));
          return reply(null, 204);
        },
      },
    });
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
    return { ...m, store, held: () => grants.map((g) => g.role) };
  }
  const stage = (role: string) => {
    const box = screen.getByRole("combobox", { name: "Add a grant" });
    for (const v of [role, "all"]) {
      fireEvent.input(box, { target: { value: v } });
      fireEvent.keyDown(box, { key: "Enter" });
    }
  };
  const save = async (server: Server) => {
    fireEvent.click(screen.getByText("Save"));
    await server.settle();
    await waitFor(() => expect(screen.queryByText("Save")).toBeNull());
  };

  it("saves a staged grant after a tab switch, with nobody else changing anything", async () => {
    const { server, held } = await editAlice();
    stage("operator");
    await comeBack(server);
    expect(screen.getByLabelText("Remove staged operator @ all")).toBeTruthy();
    await save(server);
    expect(held()).toEqual(["admin", "operator"]);
  });

  it("takes a grant away after a tab switch, though someone else added one", async () => {
    const { server, held, store } = await editAlice();
    fireEvent.click(screen.getByLabelText("Remove admin @ all"));
    store([adminGrant, { id: uuidFor("g-v"), role: "viewer", scope_kind: "all" }]);
    await comeBack(server);
    expect(screen.getByLabelText("Restore admin @ all")).toBeTruthy();
    expect(screen.getByLabelText("Remove viewer @ all")).toBeTruthy();
    await save(server);
    expect(held()).toEqual(["viewer"]);
  });

  it("does not send a staged grant someone else has stored, and sends the rest", async () => {
    const { server, held, store } = await editAlice();
    stage("operator");
    stage("viewer");
    store([adminGrant, { id: uuidFor("g-o"), role: "operator", scope_kind: "all" }]);
    await comeBack(server);
    await save(server);
    expect(server.callsTo("POST", `/users/${alice}/grants`).map((c) => c.body)).toEqual([{ role: uuidFor("r-viewer"), scope_kind: "all" }]);
    expect(held()).toEqual(["admin", "operator", "viewer"]);
  });

  it("does not send the removal of a grant that is already gone, and closes as done", async () => {
    const { server, held, store } = await editAlice();
    fireEvent.click(screen.getByLabelText("Remove admin @ all"));
    store([]);
    await comeBack(server);
    await save(server);
    expect(server.callsTo("DELETE", `/users/${alice}/grants/${adminGrant.id}`)).toEqual([]);
    expect(held()).toEqual([]);
  });

  it("stays open, says why and keeps what is staged when the server refuses", async () => {
    const { server } = await editAlice();
    server.set("POST /users/{id}/grants", reply({ status: 409, title: "Conflict", detail: "that grant already exists" }, 409));
    stage("operator");
    await comeBack(server);
    fireEvent.click(screen.getByText("Save"));
    await server.settle();
    expect(screen.getAllByText(/that grant already exists/).length).toBeGreaterThan(0);
    expect(screen.getByText("Save")).toBeTruthy();
    expect(screen.getByLabelText("Remove staged operator @ all")).toBeTruthy();
  });

  it("Cancel drops what is staged, and it does not come back on the next edit", async () => {
    const { server } = await editAlice();
    stage("operator");
    await comeBack(server);
    fireEvent.click(screen.getByText("Cancel"));
    expect(screen.queryByText(/operator @ all/)).toBeNull();
    fireEvent.click(screen.getByLabelText("Edit"));
    expect(screen.queryByLabelText("Remove staged operator @ all")).toBeNull();
  });

  // What was picked while the save was on its way would close with the form.
  it("holds the form still while it saves", async () => {
    const { server } = await editAlice();
    stage("operator");
    let answer = (_: Response) => {};
    server.set("POST /users/{id}/grants", () => new Promise<Response>((r) => { answer = r; }));
    fireEvent.click(screen.getByText("Save"));
    await waitFor(() => expect(server.callsTo("POST", `/users/${alice}/grants`)).toHaveLength(1));
    expect(screen.getByRole("combobox", { name: "Add a grant", hidden: true }).closest("[inert]")).toBeTruthy();
    answer(reply({ id: uuidFor("g-x"), role: "operator", scope_kind: "all" }, 201));
    await waitFor(() => expect(screen.queryByText("Save")).toBeNull());
    expect(document.querySelector("aside[data-blade] [inert]")).toBeNull();
  });
});

// #4398: nothing is said about a person's access before its read has answered.
describe("a person's blade, while its reads are out or lost", () => {
  const never = () => new Promise<never>(() => {});
  const down = () => reply({ status: 500, title: "Internal Server Error", detail: "the database is down" }, 500);
  const open = async (over: Table) => {
    window.history.pushState({}, "", `/?open=${uuidFor("u-alice")}`);
    const view = await mount({ over });
    await screen.findByRole("dialog");
    return view;
  };
  const blade = () => screen.getByRole("dialog").textContent ?? "";

  it("does not call the person gone while they are being read", async () => {
    await open({ "/users/{id}": never });
    expect(blade()).not.toContain("no longer available");
    expect(blade()).toContain("Loading");
  });

  it("does not say they have no sessions, tokens or links before the answer", async () => {
    await open({ "/users/{id}/sessions": never, "/users/{id}/identity-links": never });
    await waitFor(() => expect(blade()).toContain("Single sign-on"));
    expect(blade()).not.toContain("No active sessions");
    expect(blade()).not.toContain("No API tokens");
    expect(blade()).not.toContain("Not linked");
  });

  it("says why the person could not be read, and Retry reads them", async () => {
    const { server } = await open({ "/users/{id}": down });
    expect(blade()).toContain("Could not load this user: the database is down");
    expect(blade()).not.toContain("no longer available");
    server.set("/users/{id}", seed[0]);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(blade()).toContain("Single sign-on");
  });

  it("still says a person the server does not have is not available", async () => {
    await open({ "/users/{id}": () => reply({ status: 404, title: "Not Found" }, 404) });
    expect(blade()).toContain("This user is no longer available.");
  });

  it("gives Retry for sessions and links that could not be read", async () => {
    const { server } = await open({ "/users/{id}/sessions": down, "/users/{id}/identity-links": down });
    server.set("/users/{id}/sessions", { sessions: [] });
    server.set("/users/{id}/identity-links", { links: [] });
    for (const b of within(screen.getByRole("dialog")).getAllByRole("button", { name: "Retry" })) fireEvent.click(b);
    await server.settle();
    expect(blade()).toContain("No active sessions.");
    expect(blade()).toContain("Not linked");
    expect(blade()).not.toContain("Could not load");
  });
});

// The server refuses to reset an owner's password, whoever asks (#4436).
describe("Reset password on an owner", () => {
  it.each([
    ["an owner over everything", "all", false],
    ["a person who owns nothing fleet-wide", "location", true],
  ])("for %s", async (_, scope_kind, offered) => {
    const target: User = { id: uuidFor("u-own"), kind: "person", active: true, person: { username: "founder", label: "Fay Ounder" }, grants: [{ id: "g0", role: "owner", scope_kind }], groups: [] };
    await mount({ list: [...seed, target] });
    fireEvent.click(screen.getByText("Fay Ounder"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    await current.settle();
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).queryByText("Archive")).not.toBeNull();
    expect(!!within(blade).queryByText("Reset password")).toBe(offered);
  });
});

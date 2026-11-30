import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Users from "./Users";
import { USERS_KEY, ROLES_KEY, type User } from "../lib/users";
import { GROUPS_KEY } from "../lib/groups";
import { ME_KEY, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { userIdentityLinksKey } from "../lib/identityLinks";
import { answerConfirms } from "../lib/confirm.testkit";

// The Users page is a config over the shared FlatList: a directory row per
// user, a row opening the detail blade (facts, the groups it belongs to, grants,
// disable / enable, impersonate, and an inline edit), and a create Drawer. Data is
// seeded into the query cache so no server is needed; `>` grants the caller every
// permission, so every gated affordance is present.
const seed: User[] = [
  { id: uuidFor("u-alice"), kind: "person", active: true, person: { username: "alice", email: "alice@example.com", label: "Alice Ng" }, grants: [{ id: uuidFor("g1"), role: "admin", scope_kind: "all" }], groups: [{ id: uuidFor("g-hd"), name: "Help Desk" }] },
  { id: uuidFor("u-svc"), kind: "machine", active: true, machine: { name: "ingest-bot" }, grants: [] },
  { id: "u-bob", kind: "person", active: false, person: { username: "bob" }, grants: [] },
];

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

function mount() {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  // The directory list (keyed on the show-archived flag, default false), and each
  // user by id (the detail blade fetches getUser so it resolves even an
  // archived user, hidden from the list).
  qc.setQueryData([...USERS_KEY, false], seed);
  for (const pr of seed) qc.setQueryData([...USERS_KEY, pr.id], pr);
  qc.setQueryData([...ME_KEY], me);
  // Alice's single sign-on links (#2362); the others have none.
  qc.setQueryData([...userIdentityLinksKey(uuidFor("u-alice"))], [
    { id: uuidFor("l1"), identifier: "https://login.example.com|alice-sub", issuer: "https://login.example.com", subject: "alice-sub", linked_by: "root", self: false, created_at: "2026-11-20T10:00:00Z" },
  ]);
  // The grant builder's catalogs; empty is enough for the detail Drawer to render.
  qc.setQueryData([...ROLES_KEY], []);
  qc.setQueryData(["locations"], []);
  qc.setQueryData(["systems"], []);
  qc.setQueryData(["components"], []);
  // The group a user drills into (its blade self-fetches these by id).
  qc.setQueryData([...GROUPS_KEY, "g-hd"], { id: uuidFor("g-hd"), name: "help-desk", label: "Help Desk" });
  qc.setQueryData([...GROUPS_KEY, "g-hd", "members"], []);
  qc.setQueryData([...GROUPS_KEY, "g-hd", "grants"], []);
  // A Router wraps the page so its router hooks (the ?u= deep-link uses
  // useSearchParams) have a context; a catch-all route renders Users.
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Users />} />
      </Router>
    </QueryClientProvider>
  ));
}

// Every test leaves the URL where it found it: the create flow and the edit deep
// link write search params now, and a stale ?u=<id>&edit=1 would bleed into the
// next test's blade opens.
afterEach(() => window.history.pushState({}, "", "/"));

describe("Users page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("renders a directory row per user: name, username, kind, and grant count", () => {
    const { getByText, getAllByText } = mount();
    expect(getByText("Alice Ng")).toBeTruthy();
    expect(getByText("alice")).toBeTruthy(); // the username under the label
    expect(getByText("ingest-bot")).toBeTruthy(); // a machine user is shown by its name
    // Both a person and a machine badge render (capitalized via CSS): the kind reads
    // person or machine (ADR-2036), as the wire spells it.
    expect(getAllByText("person").length).toBeGreaterThan(0);
    expect(getByText("machine")).toBeTruthy();
    expect(getByText("inactive")).toBeTruthy(); // bob is disabled
  });

  it("shows the username once for a user who has no label", () => {
    // bob's username is his whole identity, so printing it as both the primary
    // line and the line beneath said the same thing twice. The shared identity
    // cell suppresses the second line when the two are equal.
    mount();
    expect(screen.getAllByText("bob")).toHaveLength(1);
  });

  it("renders an image thumbnail in the name cell for a user that has an avatar", async () => {
    // A user with human.has_avatar renders the image (lazily fetched as a data
    // URL) rather than the initials placeholder.
    const withPic: User = { id: "u-eve", kind: "person", active: true, person: { username: "eve", label: "Eve Stone", has_avatar: true }, grants: [] };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      if (url.includes("/avatar")) {
        return new Response(JSON.stringify({ image_base64: "SGVsbG8=" }), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      return new Response(JSON.stringify({ users: [withPic] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], [withPic]);
    qc.setQueryData([...ME_KEY], me);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    const img = (await screen.findByAltText("Eve Stone")) as HTMLImageElement;
    expect(img.src).toContain("data:image/jpeg;base64,SGVsbG8=");
  });

  it("renders initials (no image) in the name cell for a user without an avatar", () => {
    const noPic: User = { id: "u-frank", kind: "person", active: true, person: { username: "frank", label: "Frank Lin" }, grants: [] };
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], [noPic]);
    qc.setQueryData([...ME_KEY], me);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    expect(screen.getByText("FR")).toBeTruthy(); // initials fallback
    expect(screen.queryByAltText("Frank Lin")).toBeNull(); // no image
  });

  it("opens read-only, and the header pencil flips the profile to editable inputs and back", async () => {
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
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
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      const isDetailGet = method === "GET" && /\/users\/[^/?]+$/.test(url);
      const body = url.includes("/users") && method === "POST" ? carol : isDetailGet ? carol : { users: [...seed, carol] };
      return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    });

    mount();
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
    expect(await within(blade).findByText("Save")).toBeTruthy();
    expect((within(blade).getByLabelText("Email") as HTMLInputElement).value).toBe("carol@example.com");
  });

  it("drills from a user's group to a group blade nested over the user (user -> group)", async () => {
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    // The user blade lists the groups the user belongs to.
    const userBlade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // Click the group inside the blade (not the list badge behind it): a second
    // blade (the group) opens over the user.
    fireEvent.click(within(userBlade).getByText("Help Desk"));
    await waitFor(() => expect(document.querySelectorAll("aside[data-blade]").length).toBe(2));
  });

  it("presents the live lifecycle in the footer: Disable in the left slot, Archive in the kebab, no Purge", async () => {
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // Left slot: the reversible toggle.
    expect(within(blade).getByText("Disable")).toBeTruthy();
    // Kebab: the escalating soft delete, but not the hard delete (she is live).
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Archive")).toBeTruthy();
    expect(within(blade).queryByText("Purge")).toBeNull();
  });

  it("offers bulk Revoke all sessions / tokens in the kebab and posts to :revokeAll with the purpose", async () => {
    const calls: { url: string; method: string; body: unknown }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : (input as Request).url;
      const method = (typeof input === "string" || input instanceof URL ? init?.method : (input as Request).method) ?? "GET";
      if (url.includes(":revokeAll")) {
        const raw = typeof input === "string" || input instanceof URL ? (init?.body as string | undefined) : await (input as Request).clone().text();
        calls.push({ url, method, body: raw ? JSON.parse(raw) : null });
        return new Response(JSON.stringify({ revoked: 2 }), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      // The Sessions section's per-user list fetch: no rows needed here.
      return new Response(JSON.stringify({ sessions: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    answerConfirms(true);

    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // `>` grants user:revoke-session, so both bulk actions are in the kebab.
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Revoke all sessions")).toBeTruthy();
    expect(within(blade).getByText("Revoke all tokens")).toBeTruthy();

    // Clicking one confirms, then posts to :revokeAll with the chosen purpose.
    fireEvent.click(within(blade).getByText("Revoke all tokens"));
    await waitFor(() => expect(calls.length).toBe(1));
    expect(calls[0].url).toContain(`/users/${uuidFor("u-alice")}/sessions:revokeAll`);
    expect(calls[0].method).toBe("POST");
    expect(calls[0].body).toEqual({ purpose: "token" });
  });

  it("hides the revoke affordances on an owner target (see, not end) and says why", async () => {
    const owner: User = { id: "u-own", kind: "person", active: true, person: { username: "founder", label: "Fay Ounder" }, grants: [{ id: "g0", role: "owner", scope_kind: "all" }], groups: [] };
    // The owner's session list loads (an admin can see it); no revoke should be offered.
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      new Response(JSON.stringify({ sessions: [{ id: "s1", kind: "session", prefix: "abc123", created_at: "2026-07-13T00:00:00Z", expires_at: "2026-07-13T12:00:00Z", current: false }] }), { status: 200, headers: { "Content-Type": "application/json" } }),
    );
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], [owner]);
    qc.setQueryData([...USERS_KEY, owner.id], owner);
    qc.setQueryData([...ME_KEY], me);
    qc.setQueryData([...ROLES_KEY], []);
    qc.setQueryData(["locations"], []);
    qc.setQueryData(["systems"], []);
    qc.setQueryData(["components"], []);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    fireEvent.click(screen.getByText("Fay Ounder"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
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
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], []); // default directory hides her
    qc.setQueryData([...USERS_KEY, true], [dana]); // the "show archived" view
    qc.setQueryData([...USERS_KEY, dana.id], dana);
    qc.setQueryData([...ME_KEY], me); // `>` grants purge (user:purge:admin)
    qc.setQueryData([...ROLES_KEY], []);
    qc.setQueryData(["locations"], []);
    qc.setQueryData(["systems"], []);
    qc.setQueryData(["components"], []);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    // She is hidden until "Show archived" is on.
    expect(screen.queryByText("Dana Vale")).toBeNull();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(await screen.findByText("Dana Vale"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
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
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      if (req.method === "DELETE" && /\/users\/[^/:]+$/.test(url)) return new Response(null, { status: 204 });
      return new Response(JSON.stringify({ users: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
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
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.includes(":purge")) return new Response(null, { status: 204 });
      if (method === "GET" && /\/users\/u-dana(\?|$)/.test(url)) {
        detailRefetched = true;
        return new Response(JSON.stringify({ title: "not found" }), { status: 404, headers: { "Content-Type": "application/json" } });
      }
      return new Response(JSON.stringify({ users: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], []);
    qc.setQueryData([...USERS_KEY, true], [dana]);
    qc.setQueryData([...USERS_KEY, dana.id], dana);
    qc.setQueryData([...ME_KEY], me);
    qc.setQueryData([...ROLES_KEY], []);
    qc.setQueryData(["locations"], []);
    qc.setQueryData(["systems"], []);
    qc.setQueryData(["components"], []);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    fireEvent.click(screen.getByRole("checkbox")); // show archived
    fireEvent.click(await screen.findByText("Dana Vale"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Purge"));
    // The blade closes: no aside remains.
    await waitFor(() => expect(document.querySelector("aside[data-blade]")).toBeNull());
    // And the purged user's own detail query was not refetched (no orphan 404).
    expect(detailRefetched).toBe(false);
  });

  it("disables Create and shows an inline error for an invalid username", async () => {
    mount();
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
    mount();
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
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (method === "POST" && url.includes("/users")) {
        return new Response(JSON.stringify({ detail: "password is too common; choose a less predictable one" }), { status: 422, headers: { "Content-Type": "application/json" } });
      }
      return new Response(JSON.stringify({ users: seed }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    mount();
    fireEvent.click(screen.getByText("New user"));
    fireEvent.input(await screen.findByLabelText("Username"), { target: { value: "commonpw" } });
    fireEvent.input(screen.getByLabelText("Initial password"), { target: { value: "administrator" } });
    fireEvent.click(screen.getByText("Create user"));
    // The policy message shows (inline), and there is no head-of-form alert carrying it.
    expect(await screen.findByText(/too common/i)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("disables the footer Save when an edited username is invalid", async () => {
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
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
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...USERS_KEY, false], seed);
    for (const pr of seed) qc.setQueryData([...USERS_KEY, pr.id], pr);
    qc.setQueryData([...ME_KEY], meAlice);
    qc.setQueryData([...ROLES_KEY], []);
    qc.setQueryData(["locations"], []);
    qc.setQueryData(["systems"], []);
    qc.setQueryData(["components"], []);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={() => <Users />} /></Router>
      </QueryClientProvider>
    ));
    fireEvent.click(screen.getByText("Alice Ng")); // alice is the signed-in user
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).queryByText("Reset password")).toBeNull();
  });

  it("resets a user's password from the kebab and confirms", async () => {
    let resetCalled = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (method === "POST" && url.includes(":resetPassword")) {
        resetCalled = true;
        return new Response(null, { status: 204 });
      }
      return new Response(JSON.stringify({ users: seed }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // Reset password is in the kebab; it opens an inline panel with its own field.
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Reset password"));
    fireEvent.click(within(blade).getByRole("button", { name: /generate/i }));
    fireEvent.click(within(blade).getByText("Set password"));
    await waitFor(() => expect(resetCalled).toBe(true));
    expect(await within(blade).findByText(/password set/i)).toBeTruthy();
  });

  it("narrows the directory through the FilterBar (kind:machine keeps only the bot)", async () => {
    const { queryByText } = mount();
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
  afterEach(() => vi.restoreAllMocks());

  const fields = async () => {
    mount();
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
    mount();
    // The blade footer's edit pair is the witness: Save renders only in edit mode.
    await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
  });

  it("lists a person's identity links and links a new one by iss|sub", async () => {
    mount();
    fireEvent.click(screen.getByText("Alice Ng"));
    const blade = await waitFor(() => {
      const el = document.querySelector("aside[data-blade]");
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(within(blade).getByText("Single sign-on")).toBeTruthy();
    expect(within(blade).getByText("alice-sub")).toBeTruthy();
    expect(within(blade).getByText(/Linked by root/)).toBeTruthy();
    const calls: { method: string; url: string; body: string }[] = [];
    vi.stubGlobal("fetch", vi.fn(async (req: Request) => {
      calls.push({ method: req.method, url: req.url, body: await req.clone().text() });
      return Response.json({ links: [] }, { status: req.method === "POST" ? 201 : 200 });
    }));
    fireEvent.input(within(blade).getByLabelText("Identity (iss|sub)"), { target: { value: "https://login.example.com|alice-2" } });
    fireEvent.click(within(blade).getByText("Link"));
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    const post = calls.find((c) => c.method === "POST")!;
    expect(post.url).toContain(`/users/${uuidFor("u-alice")}/identity-links`);
    expect(JSON.parse(post.body)).toEqual({ identifier: "https://login.example.com|alice-2" });
    vi.unstubAllGlobals();
  });
});

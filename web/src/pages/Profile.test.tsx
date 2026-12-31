import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
const h = vi.hoisted(() => ({ acting: null as { target: string; mode: string } | null }));
vi.mock("../lib/impersonation", async (load) => ({ ...(await load<object>()), actingAs: () => h.acting }));

import Profile from "./Profile";
import { type Me } from "../lib/auth";
import { answerConfirms } from "../lib/confirm.testkit";
import { serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { uuidFor } from "../lib/testids";
import { held, shortSaveWait, toastTitles } from "../testing/slow_save";
import { reply } from "../testing/server";

// The Profile page is the signed-in operator's own account surface. Its avatar
// section renders the current picture (fetched as base64 and wrapped in a data
// URL) when the user has one, or the initials placeholder when it does not,
// with Upload and Remove controls. The fake server answers who is signed in, the
// avatar and the session list.
const jpegB64 = "/9j/4AAQSkZJRg==";

function meWith(hasAvatar: boolean, email?: string): Me {
  return {
    user: { id: "u-me", kind: "person" },
    person: { username: "ada", label: "Ada Lovelace", has_avatar: hasAvatar, email },
    permissions: [">"],
    grants: [{ role: "owner", scope_kind: "all" }],
  };
}

// What the API answers for the signed-in operator; a test adds the routes it drives.
async function mount(hasAvatar: boolean, email?: string, routes: Table = {}) {
  const server = serve({
    "/auth/me": meWith(hasAvatar, email),
    "/auth/me/avatar": { image_base64: jpegB64 },
    "/auth/me/sessions": { sessions: [] },
    "/auth/me/identity-links": { links: [] },
    "/auth/status": { owner_exists: true },
    "/users/{id}": { id: "u-me", groups: [] },
    ...routes,
  });
  const r = render(() => (
    <SignedIn><Profile /></SignedIn>
  ));
  await server.settle();
  return Object.assign(r, { server });
}

describe("Profile avatar", () => {
  afterEach(() => vi.restoreAllMocks());

  it("renders the profile picture as an image when the user has one", async () => {
    await mount(true);
    const img = await waitFor(() => {
      const el = document.querySelector('img[alt="Your profile picture"]') as HTMLImageElement | null;
      if (!el) throw new Error("no avatar image yet");
      return el;
    });
    expect(img.src).toContain(jpegB64);
  });

  it("renders the initials placeholder when the user has no picture", async () => {
    await mount(false);
    // Initials from the label (Ada Lovelace -> AD), and no image element.
    expect(await screen.findByText("AD")).toBeTruthy();
    expect(document.querySelector('img[alt="Your profile picture"]')).toBeNull();
  });

  it("calls the remove endpoint when Remove is clicked", async () => {
    const { server } = await mount(true, undefined, { "POST /auth/me:removeAvatar": () => new Response(null, { status: 204 }) });
    const remove = await screen.findByText("Remove");
    fireEvent.click(remove);
    await waitFor(() => expect(server.callsTo("POST", "/auth/me:removeAvatar")).toHaveLength(1));
  });
});

// A read-only session (#3236, #4252) can change nothing, so its page shows its
// writes grey, each saying why. The server reports it on /auth/me; a normal user's
// page keeps every action.
describe("Profile on a read-only session", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    h.acting = null;
  });

  const guestMe = (): Me => ({
    user: { id: "u-guest", kind: "person" },
    person: { username: "guest", label: "Guest" },
    permissions: ["location:read"],
    grants: [{ role: "guest", scope_kind: "all" }],
    read_only: true,
  });
  const writes = ["Save profile", "Change password", "Upload", "Create token"];
  const session = { id: "s1", kind: "session", prefix: "aaa", created_at: "2026-07-13T00:00:00Z", expires_at: "2026-07-13T12:00:00Z", current: false };

  for (const [who, reason] of [
    ["a guest", "Read-only: a guest cannot change anything"],
    ["a View as session", "Read-only while you view as ada"],
  ]) {
    it(`greys every write for ${who}, and sends none`, async () => {
      h.acting = who === "a guest" ? null : { target: "ada", mode: "view_as" };
      const { server, container } = await mount(false, undefined, { "/auth/me": guestMe(), "/auth/me/sessions": { sessions: [session] } });
      expect(await screen.findByDisplayValue("Guest")).toBeTruthy();
      for (const name of [...writes, "Revoke"]) {
        const button = screen.getByRole("button", { name });
        expect(button.getAttribute("aria-disabled"), name).toBe("true");
        expect(button.getAttribute("aria-description"), name).toBe(reason);
        // Reachable by the keyboard, unlike a natively disabled button.
        expect((button as HTMLButtonElement).disabled, name).toBe(false);
        expect(button.tabIndex, name).toBe(0);
        fireEvent.click(button);
      }
      fireEvent.submit(container.querySelector("form")!);
      fireEvent.change(container.querySelector("input[type=file]")!);
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(server.calls.filter((c) => c.method !== "GET")).toEqual([]);
      expect((screen.getByLabelText("Label") as HTMLInputElement).disabled).toBe(true);
    });
  }

  it("keeps every action for a normal user", async () => {
    await mount(false);
    for (const name of writes) expect((await screen.findByRole("button", { name })).getAttribute("aria-disabled")).toBeNull();
  });
});

describe("Profile bulk revoke", () => {
  afterEach(() => vi.restoreAllMocks());

  it("offers Revoke all for tokens and posts to :revokeAll with the purpose", async () => {
    // One session (so the sessions Revoke all is hidden, nothing but the current) and two
    // tokens (so the tokens Revoke all shows), and capture the bulk-revoke POST.
    const session = (id: string, kind: string, prefix: string, current: boolean, expires: string) => ({ id, kind, prefix, created_at: "2026-07-13T00:00:00Z", expires_at: expires, current });
    const { server } = await mount(false, undefined, {
      "/auth/me/sessions": {
        sessions: [
          session("s1", "session", "aaa", true, "2026-07-13T12:00:00Z"),
          session("t1", "token", "bbb", false, "2026-10-11T00:00:00Z"),
          session("t2", "token", "ccc", false, "2026-10-11T00:00:00Z"),
        ],
      },
      "POST /auth/me/sessions:revokeAll": { revoked: 2 },
    });
    answerConfirms(true);

    // With one (current) session there is nothing else to revoke, so only the tokens
    // section shows a Revoke all. Clicking it confirms then posts purpose=token.
    const btn = await screen.findByRole("button", { name: /revoke all/i });
    fireEvent.click(btn);
    const revokes = () => server.callsTo("POST", "/auth/me/sessions:revokeAll");
    await waitFor(() => expect(revokes()).toHaveLength(1));
    expect(revokes()[0].body).toEqual({ purpose: "token" });
  });
});

describe("Profile form controls are labelled", () => {
  afterEach(() => vi.restoreAllMocks());

  it("renders Username and Email as facts, and Name as a labelled input", async () => {
    await mount(false);
    // Username and Email are no longer textboxes, they render as facts.
    expect(screen.queryByRole("textbox", { name: "Username" })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Email" })).toBeNull();
    // Username and email values are visible text.
    expect(screen.getByText("ada")).toBeTruthy();
    // Unset email shows "not set".
    expect(screen.getByText("not set")).toBeTruthy();
    // Name is still a labelled input.
    const nameInput = screen.getByLabelText("Label");
    expect(nameInput).toBeTruthy();
    expect((nameInput as HTMLInputElement).type).toBe("text");
  });

  it("renders a set email as visible text and hides 'not set'", async () => {
    await mount(false, "ada@example.com");
    // Email is not a textbox, it renders as a fact.
    expect(screen.queryByRole("textbox", { name: "Email" })).toBeNull();
    // Email value is visible text.
    expect(screen.getByText("ada@example.com")).toBeTruthy();
    // "not set" is absent when email is set.
    expect(screen.queryByText("not set")).toBeNull();
  });
});

// The token drawer's lifetime field, converted by #724. It carried `min="1"
// max="365"` from the day it was written and neither could ever fire: the
// drawer's Create button is portaled outside the <form>, so the browser never
// validates on the path that submits, and a 400-day token was refused by the
// server's 422 after a round trip.
//
// The rule is now `tokenTtlError` and it is asserted THROUGH the surface, driving
// the same rail button an operator clicks rather than calling the validator.
describe("Profile token lifetime", () => {
  afterEach(() => vi.restoreAllMocks());

  async function openTokenDrawer() {
    const { server } = await mount(false);
    fireEvent.click(await screen.findByRole("button", { name: /create token/i }));
    const ttl = (await waitFor(() => {
      const el = document.querySelector("#tok-ttl");
      if (!el) throw new Error("no lifetime field yet");
      return el;
    })) as HTMLInputElement;
    return { ttl, server };
  }

  // The rail's Create button, which is the drawer's own and not the page's.
  const createBtn = () =>
    screen.getAllByRole("button", { name: /create token/i }).at(-1) as HTMLButtonElement;

  it("refuses a lifetime past the cap on the path that submits", async () => {
    const { ttl, server } = await openTokenDrawer();
    fireEvent.input(document.querySelector("#tok-desc") as HTMLInputElement, { target: { value: "ci pipeline" } });
    fireEvent.input(ttl, { target: { value: "400" } });
    expect(await screen.findByText(/cannot outlive 365 days/i)).toBeTruthy();
    expect(createBtn().disabled).toBe(true);
    const before = server.calls.length;
    fireEvent.click(createBtn());
    expect(server.calls.length).toBe(before);
  });

  it("accepts an empty lifetime, which is the server's default rather than a zero", async () => {
    const { ttl } = await openTokenDrawer();
    fireEvent.input(document.querySelector("#tok-desc") as HTMLInputElement, { target: { value: "ci pipeline" } });
    fireEvent.input(ttl, { target: { value: "" } });
    expect(createBtn().disabled).toBe(false);
  });
});

// The permission list is long for an admin, and the count is what most visits
// want: it sits closed under a disclosure that says how many (#2485).
describe("Profile access", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows the permission count closed, and the list on opening", async () => {
    await mount(false);
    const trigger = await screen.findByRole("button", { name: "Permissions (1)" });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Every permission")).toBeNull();
    fireEvent.click(trigger);
    // The bare ">" wildcard reads as what it means, never as a lone chip (#2447).
    await waitFor(() => expect(screen.getByText("Every permission")).toBeTruthy());
    expect(screen.queryByText(">")).toBeNull();
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
  });
});

// Roles and scope are rows, not a prose paragraph and a grant chip (#2447).
describe("Profile access rows", () => {
  afterEach(() => vi.restoreAllMocks());
  it("lists each role grant with its scope in words", async () => {
    await mount(false);
    const rows = await screen.findByTestId("access-rows");
    expect(rows.textContent).toMatch(/Role/);
    expect(rows.textContent).toMatch(/Everywhere/);
  });
});

// #3913: the password form's values live on the page, so discarding them in the
// drawer has to empty them there too.
describe("Profile change password", () => {
  it("opens empty again after what was typed is discarded", async () => {
    await mount(false);
    fireEvent.click(await screen.findByRole("button", { name: "Change password" }));
    const current = () => screen.getByLabelText("Current password") as HTMLInputElement;
    await waitFor(() => expect(current()).toBeTruthy());
    fireEvent.focusIn(current());
    fireEvent.input(current(), { target: { value: "hunter2hunter2" } });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    fireEvent.click(await screen.findByRole("button", { name: "Discard" }));
    await waitFor(() => expect(screen.queryByLabelText("Current password")).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "Change password" }));
    await waitFor(() => expect(current().value).toBe(""));
  });
});

// The Groups row reads the caller's user record, which the server gates on
// user:read:admin over the whole fleet. A caller without it must not ask (#3934):
// the refusal shows as a failed request and a console error on every load.
describe("Profile groups", () => {
  afterEach(() => vi.restoreAllMocks());

  const meHolding = (permissions: string[], fleet: string[]): Me => ({
    ...meWith(false),
    permissions,
    fleet_permissions: fleet,
  });
  const userReads = (calls: { path: string }[]) => calls.filter((c) => c.path === "/users/u-me");

  it.each([
    ["a viewer", ["*:read"], ["*:read"]],
    ["an admin of one location only", ["*:read", "user:read:admin"], []],
  ])("does not ask for the user record as %s, and shows no Groups row", async (_who, permissions, fleet) => {
    const { server } = await mount(false, undefined, { "/auth/me": meHolding(permissions, fleet) });
    const rows = await screen.findByTestId("access-rows");
    await server.settle();
    expect(userReads(server.calls)).toHaveLength(0);
    expect(rows.textContent).not.toMatch(/Groups/);
  });

  it("lists the groups of a caller who may read the user record", async () => {
    await mount(false, undefined, {
      "/auth/me": meHolding([">"], [">"]),
      "/users/{id}": {
        id: "u-me",
        groups: [{ id: uuidFor("av-techs"), name: "av-techs" }],
      },
    });
    expect(await screen.findByText("av-techs")).toBeTruthy();
  });
});

describe("Profile groups that could not load (#4490)", () => {
  const who: Me = { ...meWith(false), permissions: [">"], fleet_permissions: [">"] };

  it("keeps the row, says so, and reads them again on Retry", async () => {
    const { server } = await mount(false, undefined, { "/auth/me": who, "/users/{id}": () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502) });
    const rows = screen.getByTestId("access-rows");
    expect(rows.textContent).toContain("Could not load your groups");
    server.set("/users/{id}", { id: "u-me", groups: [] });
    fireEvent.click(within(rows).getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(rows.textContent).not.toContain("Could not load");
  });

  it("says a refused read may not be seen, with no Retry", async () => {
    await mount(false, undefined, { "/auth/me": who, "/users/{id}": () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403) });
    const rows = screen.getByTestId("access-rows");
    expect(rows.textContent).toContain("You may not see your groups.");
    expect(within(rows).queryByRole("button", { name: "Retry" })).toBeNull();
  });
});

describe("saving the profile (#4182)", () => {
  it("sends nothing when the name is as it was", async () => {
    const { server } = await mount(false);
    fireEvent.click(screen.getByRole("button", { name: "Save profile" }));
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });
});

// A token's value is shown once: closing before the answer loses it (#4180).
describe("a Create token closed while it is out", () => {
  shortSaveWait();

  it("says the value will be lost, then that the token was made and to revoke it", async () => {
    const h = held();
    await mount(false, undefined, { "POST /auth/me/tokens": h.route });
    fireEvent.click((await screen.findAllByRole("button", { name: /create token/i }))[0]);
    fireEvent.input(await waitFor(() => document.querySelector("#tok-desc") as HTMLInputElement), { target: { value: "ci" } });
    fireEvent.click(screen.getAllByRole("button", { name: /create token/i }).at(-1)!);
    await screen.findByText(/you will never see the token's value/i);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    h.answer(reply({ token: "secret-value", prefix: "og_1", expires_at: "2027-01-01T00:00:00Z" }, 201));
    await waitFor(() => expect(toastTitles()).toEqual(["The token was made. Its value cannot be shown, so revoke it."]));
    // Nor does the next drawer show it.
    fireEvent.click(screen.getAllByRole("button", { name: /create token/i })[0]);
    expect(screen.queryByDisplayValue("secret-value")).toBeNull();
    expect(screen.queryByText("secret-value")).toBeNull();
  });
});

describe("Profile, before its access reads answer (#4398)", () => {
  const never = () => new Promise<never>(() => {});

  it("does not say there are no sessions, tokens or links", async () => {
    await mount(false, undefined, {
      "/auth/me/sessions": never,
      "/auth/me/identity-links": never,
      "/auth/status": { owner_exists: true, sso_providers: ["corp"] },
    });
    const says = () => document.body.textContent ?? "";
    await waitFor(() => expect(says()).toContain("Single sign-on"));
    expect(says()).not.toContain("No active sessions");
    expect(says()).not.toContain("No API tokens");
    expect(says()).not.toContain("Not linked");
  });
});

describe("Profile, when the sessions read fails (#4398)", () => {
  it("says why on the tokens card too, and Retry reads it again", async () => {
    const down = () => reply({ status: 500, title: "Internal Server Error", detail: "the database is down" }, 500);
    const { server } = await mount(false, undefined, { "/auth/me/sessions": down });
    const says = () => document.body.textContent ?? "";
    expect(says()).toContain("Could not load your tokens: the database is down");
    server.set("/auth/me/sessions", { sessions: [] });
    const retries = screen.getAllByRole("button", { name: "Retry" });
    expect(retries).toHaveLength(2);
    fireEvent.click(retries[1]);
    await server.settle();
    expect(says()).toContain("No API tokens.");
    expect(says()).not.toContain("Could not load");
  });
});

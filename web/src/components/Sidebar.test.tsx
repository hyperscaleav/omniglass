import { describe, it, expect } from "vitest";
import { render, screen, waitFor } from "../testing/render";
import Sidebar from "./Sidebar";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";

// The identity footer in the rail shows the signed-in operator's own profile
// picture when they have one (fetched from the self route as base64, wrapped in a
// data URL) or their initials when they do not. The user and the self avatar
// endpoint are answered by the fake server, so no real server is needed.
const jpegB64 = "/9j/4AAQSkZJRg==";
const shell = { "/auth/status": { lab: false }, "/simulation": { connected: false } };

function meWith(hasAvatar: boolean, roles: string[] = []): Me {
  return {
    user: { id: "u-me", kind: "person" },
    person: { username: "ada", label: "Ada Lovelace", has_avatar: hasAvatar },
    permissions: [">"],
    grants: roles.map((role) => ({ role, scope_kind: "all" })),
  };
}

function mount(hasAvatar: boolean, roles: string[] = []) {
  serve({ ...shell, "/auth/me": meWith(hasAvatar, roles), "/auth/me/avatar": { image_base64: jpegB64 } });
  return render(() => <Sidebar collapsed={false} onToggle={() => {}} />);
}

describe("Sidebar identity avatar", () => {
  it("renders the operator's own picture as an image when they have one", async () => {
    mount(true);
    const img = await waitFor(() => {
      const el = document.querySelector('img[alt="Your profile picture"]') as HTMLImageElement | null;
      if (!el) throw new Error("no avatar image yet");
      return el;
    });
    expect(img.src).toContain(jpegB64);
  });

  it("renders initials when the operator has no picture", async () => {
    mount(false);
    // Initials are the first two letters of the label (uppercased by CSS, so
    // the DOM text is "Ad"), and there is no image element.
    expect(await screen.findByText("Ad")).toBeTruthy();
    expect(document.querySelector('img[alt="Your profile picture"]')).toBeNull();
  });
});

// The Catalog rail collapsed to a single leaf (the browse prototype): no
// section headers remain in the rail, and the entry is ungated, so the floor
// viewer keeps it (the page itself permission-filters its rows).
async function mountPerms(permissions: string[]) {
  const server = serve({ ...shell, "/auth/me": { ...meWith(false), permissions } });
  const r = render(() => <Sidebar collapsed={false} onToggle={() => {}} />);
  await server.settle();
  return r;
}

describe("Sidebar catalog entry", () => {
  const titles = () => Array.from(document.querySelectorAll("li.menu-title")).map((el) => el.textContent);

  it("renders Catalog as a single leaf link, with no section headers left in the rail", async () => {
    await mountPerms([">"]);
    const link = document.querySelector('a[href="/catalog"]');
    expect(link?.textContent).toContain("Catalog");
    expect(titles()).toEqual([]);
  });

  it("keeps the Catalog leaf for a *:read floor viewer", async () => {
    await mountPerms(["*:read"]);
    expect(document.querySelector('a[href="/catalog"]')).toBeTruthy();
  });
});

// The card under the name says which roles the person holds. It must not stop at the
// first grant: a viewer who was later made an admin reads "viewer, admin" (#3473).
describe("Sidebar identity role", () => {
  it("names every role held, in grant order", async () => {
    mount(false, ["viewer", "admin"]);
    await waitFor(() => expect(screen.getByTestId("identity-role").textContent).toBe("viewer, admin"));
  });

  it("names a role once when it is held on two scopes", async () => {
    mount(false, ["viewer", "viewer", "admin"]);
    await waitFor(() => expect(screen.getByTestId("identity-role").textContent).toBe("viewer, admin"));
  });

  it("names a single role as before", async () => {
    mount(false, ["admin"]);
    await waitFor(() => expect(screen.getByTestId("identity-role").textContent).toBe("admin"));
  });

  it("falls back to the user kind with no grants", async () => {
    mount(false);
    await waitFor(() => expect(screen.getByTestId("identity-role").textContent).toBe("person"));
  });
});

// A keyboard user must be able to see where focus is (#3940). daisyUI's menu
// turns the outline off and paints only the hover tint, so the rail puts a ring
// back on every row it can focus. jsdom cannot measure the paint, so this holds
// the classes; the look is shown in the PR's captures.
describe("Sidebar focus ring", () => {
  it.each([false, true])("rings a focused row (collapsed: %s)", async (collapsed) => {
    const server = serve({ ...shell, "/auth/me": meWith(false), "/auth/me/avatar": { image_base64: jpegB64 } });
    render(() => <Sidebar collapsed={collapsed} onToggle={() => {}} />);
    await server.settle();
    const menu = document.querySelector("ul.menu")!;
    expect(menu.querySelector("a[href]")).toBeTruthy();
    expect(menu.className).toContain("[&_:is(a,summary):focus-visible]:outline-2!");
    expect(menu.className).toContain("[&_:is(a,summary):focus-visible]:outline-primary!");
  });
});

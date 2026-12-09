import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, waitFor } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Sidebar from "./Sidebar";
import { ME_KEY, type Me } from "../lib/auth";

// The identity footer in the rail shows the signed-in operator's own profile
// picture when they have one (fetched from the self route as base64, wrapped in a
// data URL) or their initials when they do not. Data is seeded into the query
// cache and the self avatar endpoint is stubbed on fetch, so no server is needed.
const jpegB64 = "/9j/4AAQSkZJRg==";

function meWith(hasAvatar: boolean, roles: string[] = []): Me {
  return {
    user: { id: "u-me", kind: "person" },
    person: { username: "ada", label: "Ada Lovelace", has_avatar: hasAvatar },
    permissions: [">"],
    grants: roles.map((role) => ({ role, scope_kind: "all" })),
  };
}

function mount(hasAvatar: boolean, roles: string[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], meWith(hasAvatar, roles));
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Sidebar collapsed={false} onToggle={() => {}} />} />
      </Router>
    </QueryClientProvider>
  ));
}

describe("Sidebar identity avatar", () => {
  afterEach(() => vi.restoreAllMocks());

  it("renders the operator's own picture as an image when they have one", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : (input as Request).url;
      if (url.includes("/auth/me/avatar")) {
        return new Response(JSON.stringify({ image_base64: jpegB64 }), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      return new Response(JSON.stringify(meWith(true)), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    mount(true);
    const img = await waitFor(() => {
      const el = document.querySelector('img[alt="Your profile picture"]') as HTMLImageElement | null;
      if (!el) throw new Error("no avatar image yet");
      return el;
    });
    expect(img.src).toContain(jpegB64);
  });

  it("renders initials when the operator has no picture", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(
      async () => new Response(JSON.stringify(meWith(false)), { status: 200, headers: { "Content-Type": "application/json" } }),
    );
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
function mountPerms(permissions: string[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], { ...meWith(false), permissions });
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Sidebar collapsed={false} onToggle={() => {}} />} />
      </Router>
    </QueryClientProvider>
  ));
}

describe("Sidebar catalog entry", () => {
  const titles = () => Array.from(document.querySelectorAll("li.menu-title")).map((el) => el.textContent);

  it("renders Catalog as a single leaf link, with no section headers left in the rail", () => {
    mountPerms([">"]);
    const link = document.querySelector('a[href="/catalog"]');
    expect(link?.textContent).toContain("Catalog");
    expect(titles()).toEqual([]);
  });

  it("keeps the Catalog leaf for a *:read floor viewer", () => {
    mountPerms(["*:read"]);
    expect(document.querySelector('a[href="/catalog"]')).toBeTruthy();
  });
});

// The card under the name says which roles the person holds. It must not stop at the
// first grant: a viewer who was later made an admin reads "viewer, admin" (#3473).
describe("Sidebar identity role", () => {
  it("names every role held, in grant order", () => {
    mount(false, ["viewer", "admin"]);
    expect(screen.getByTestId("identity-role").textContent).toBe("viewer, admin");
  });

  it("names a role once when it is held on two scopes", () => {
    mount(false, ["viewer", "viewer", "admin"]);
    expect(screen.getByTestId("identity-role").textContent).toBe("viewer, admin");
  });

  it("names a single role as before", () => {
    mount(false, ["admin"]);
    expect(screen.getByTestId("identity-role").textContent).toBe("admin");
  });

  it("falls back to the user kind with no grants", () => {
    mount(false);
    expect(screen.getByTestId("identity-role").textContent).toBe("person");
  });
});

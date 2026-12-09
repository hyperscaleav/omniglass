import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, waitFor } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Sidebar from "./Sidebar";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";

// The identity footer in the rail shows the signed-in operator's own profile
// picture when they have one (fetched from the self route as base64, wrapped in a
// data URL) or their initials when they do not. The user and the self avatar
// endpoint are answered by the fake server, so no real server is needed.
const jpegB64 = "/9j/4AAQSkZJRg==";
const shell = { "/auth/status": { lab: false }, "/simulation": { connected: false } };

function meWith(hasAvatar: boolean): Me {
  return {
    user: { id: "u-me", kind: "person" },
    person: { username: "ada", label: "Ada Lovelace", has_avatar: hasAvatar },
    permissions: [">"],
    grants: [],
  };
}

function mount(hasAvatar: boolean) {
  serve({ ...shell, "/auth/me": meWith(hasAvatar), "/auth/me/avatar": { image_base64: jpegB64 } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Sidebar collapsed={false} onToggle={() => {}} />} />
      </Router>
    </QueryClientProvider>
  ));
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
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Sidebar collapsed={false} onToggle={() => {}} />} />
      </Router>
    </QueryClientProvider>
  ));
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

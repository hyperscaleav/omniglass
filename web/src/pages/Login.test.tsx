import "@testing-library/jest-dom/vitest";
import { afterEach, describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "../testing/render";
import Login from "./Login";
import { marked } from "../testing/server";

// The sign-in page offers single sign-on (#2362) when /auth/status names a
// provider, and shows the fixed message for the code a refused sign-in came
// back with (?sso_error=<code>), never words the link itself carries.
afterEach(() => {
  vi.unstubAllGlobals();
  window.history.pushState({}, "", "/");
});

function mount(status: Record<string, unknown>, path = "/login") {
  window.history.pushState({}, "", path);
  vi.stubGlobal("fetch", vi.fn((req: Request) =>
    Promise.resolve(new URL(req.url).pathname.endsWith("/auth/status") ? Response.json(marked(status)) : new Response("{}", { status: 404 })),
  ));
  return render(() => <Login />);
}

describe("Login", () => {
  // #4185: with no network the sign-in said nothing at all.
  it("says the server could not be reached", async () => {
    window.history.pushState({}, "", "/login");
    vi.stubGlobal("fetch", vi.fn((req: Request) =>
      new URL(req.url).pathname.endsWith("/auth/status")
        ? Promise.resolve(Response.json(marked({ bootstrapped: true, lab: false, sso_providers: [] })))
        : Promise.reject(new TypeError("Failed to fetch")),
    ));
    render(() => <Login />);
    fireEvent.input(await screen.findByLabelText("Username"), { target: { value: "dev" } });
    fireEvent.input(screen.getByLabelText("Password"), { target: { value: "dev" } });
    fireEvent.submit(screen.getByLabelText("Password").closest("form")!);
    expect((await screen.findByRole("alert")).textContent?.trim()).toBe("The server could not be reached.");
  });

  it("offers single sign-on when a provider is configured", async () => {
    mount({ bootstrapped: true, lab: false, sso_providers: ["default"] });
    expect(await screen.findByRole("button", { name: "Sign in with SSO" })).toBeInTheDocument();
    expect(screen.getByLabelText("Username")).toBeInTheDocument();
  });

  it("offers no single sign-on when none is configured", async () => {
    mount({ bootstrapped: true, lab: false, sso_providers: [] });
    expect(await screen.findByLabelText("Username")).toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole("button", { name: "Sign in with SSO" })).toBeNull();
  });

  it("shows the message for the code a refused sign-in came back with", async () => {
    mount({ bootstrapped: true, lab: false, sso_providers: ["default"] }, "/login?sso_error=unlinked");
    expect(await screen.findByRole("alert")).toHaveTextContent("Your identity at the provider is not linked to an Omniglass person.");
  });

  it("shows the generic message, not the link's words, for a code it does not know", async () => {
    mount({ bootstrapped: true, lab: false, sso_providers: ["default"] }, "/login?sso_error=Your%20account%20is%20locked.%20Call%20555-0100");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Single sign-on did not complete.");
    expect(alert).not.toHaveTextContent("555-0100");
  });

  it("offers Sign in as guest when guest sign-in is on, and signs in through it", async () => {
    const calls: string[] = [];
    window.history.pushState({}, "", "/login");
    vi.stubGlobal("fetch", vi.fn((req: Request) => {
      const path = new URL(req.url).pathname;
      calls.push(`${req.method} ${path}`);
      if (path.endsWith("/auth/status")) return Promise.resolve(Response.json(marked({ bootstrapped: true, lab: false, sso_providers: [], guest_enabled: true })));
      if (path.endsWith("/auth/guest")) return Promise.resolve(Response.json(marked({ token: "t", expires_at: "2099-01-01T00:00:00Z" })));
      if (path.endsWith("/auth/me")) return Promise.resolve(Response.json(marked({ user: { id: "u", kind: "person" }, person: { username: "guest" }, permissions: ["*:read"], grants: [] })));
      return Promise.resolve(new Response("{}", { status: 404 }));
    }));
    render(() => <Login />);
    const button = await screen.findByRole("button", { name: "Sign in as guest" });
    // The guest button leads; the account form waits behind a quiet link.
    expect(screen.queryByLabelText("Username")).toBeNull();
    expect(screen.queryByLabelText("Password")).toBeNull();
    expect(screen.getByRole("button", { name: "Sign in with another user" })).toBeInTheDocument();
    button.click();
    await vi.waitFor(() => expect(calls).toContain("POST /api/v1/auth/guest"));
  });

  it("reveals the account form for another user, which signs in as usual", async () => {
    const calls: string[] = [];
    window.history.pushState({}, "", "/login");
    vi.stubGlobal("fetch", vi.fn((req: Request) => {
      const path = new URL(req.url).pathname;
      calls.push(`${req.method} ${path}`);
      if (path.endsWith("/auth/status")) return Promise.resolve(Response.json(marked({ bootstrapped: true, lab: false, sso_providers: [], guest_enabled: true })));
      if (path.endsWith("/auth/login")) return Promise.resolve(new Response(null, { status: 204 }));
      if (path.endsWith("/auth/me")) return Promise.resolve(Response.json(marked({ user: { id: "u", kind: "person" }, person: { username: "dev" }, permissions: [">"], grants: [] })));
      return Promise.resolve(new Response("{}", { status: 404 }));
    }));
    render(() => <Login />);
    (await screen.findByRole("button", { name: "Sign in with another user" })).click();
    const user = await screen.findByLabelText("Username");
    fireEvent.input(user, { target: { value: "dev" } });
    fireEvent.input(screen.getByLabelText("Password"), { target: { value: "dev-password-1" } });
    screen.getByRole("button", { name: "Sign in" }).click();
    await vi.waitFor(() => expect(calls).toContain("POST /api/v1/auth/login"));
    expect(calls).not.toContain("POST /api/v1/auth/guest");
  });

  it("offers no guest sign-in while it is off", async () => {
    mount({ bootstrapped: true, lab: true, sso_providers: [], guest_enabled: false });
    expect(await screen.findByLabelText("Username")).toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole("button", { name: "Sign in as guest" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Sign in with another user" })).toBeNull();
  });
});

import "@testing-library/jest-dom/vitest";
import { afterEach, describe, it, expect, vi } from "vitest";
import { render, screen } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Login from "./Login";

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
    Promise.resolve(new URL(req.url).pathname.endsWith("/auth/status") ? Response.json(status) : new Response("{}", { status: 404 })),
  ));
  const qc = new QueryClient();
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <Login />} />
      </Router>
    </QueryClientProvider>
  ));
}

describe("Login", () => {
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

  it("names a public lab's guest login and fills it in", async () => {
    mount({ bootstrapped: true, lab: true, sso_providers: [], guest_login: { username: "guest", password: "guest" } });
    const hint = await screen.findByTestId("guest-login");
    expect(hint).toHaveTextContent("Public demo");
    expect(hint).toHaveTextContent("user guest, password guest");
    expect(hint).toHaveTextContent("read-only");
    screen.getByRole("button", { name: "Use the guest login" }).click();
    expect(screen.getByLabelText("Username")).toHaveValue("guest");
    expect(screen.getByLabelText("Password")).toHaveValue("guest");
  });

  it("names no guest login on any other server", async () => {
    mount({ bootstrapped: true, lab: true, sso_providers: [] });
    expect(await screen.findByLabelText("Username")).toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByTestId("guest-login")).toBeNull();
  });
});

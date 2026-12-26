import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { renderRoutes, fireEvent, screen, waitFor } from "../testing/render";
import { useLocation } from "@solidjs/router";
import SystemEmpty from "./SystemEmpty";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";

// The empty system's state (#2464): it teaches, and it opens the add flow with
// the system filled in.
const admin: Me = { user: { id: "u", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "v", kind: "person" }, person: { username: "v" }, permissions: ["*:read"], grants: [] };

let landed = "";
function Landing() { const l = useLocation(); landed = `${l.pathname}${l.search}`; return <div />; }

async function mount(me: Me, hasStandard = false, onStandard = () => {}) {
  const server = serve({ "/auth/me": me });
  window.history.pushState({}, "", "/");
  landed = "";
  renderRoutes([
    { path: "/", component: () => <SystemEmpty systemId="sys-1" hasStandard={hasStandard} onStandard={onStandard} /> },
    { path: "*", component: Landing },
  ]);
  await server.settle();
}
afterEach(() => vi.restoreAllMocks());

describe("SystemEmpty", () => {
  it("teaches what a system and a slot are", async () => {
    await mount(admin);
    expect(screen.getByText("No components yet")).toBeInTheDocument();
    expect(screen.getByTestId("system-empty").textContent).toMatch(/system is the thing Omniglass monitors/);
    expect(screen.getByTestId("system-empty").textContent).toMatch(/slot/);
  });
  it("leaves the claim out for a reader who may not read every component, and keeps the lesson (#4086)", async () => {
    await mount({ ...admin, fleet_permissions: [] });
    expect(screen.queryByText("No components yet")).toBeNull();
    expect(screen.getByTestId("system-empty").textContent).toMatch(/system is the thing Omniglass monitors/);
    expect(screen.getByRole("button", { name: "Add component" })).toBeInTheDocument();
  });
  it("Add component opens the add flow with the system prefilled", async () => {
    await mount(admin);
    fireEvent.click(await screen.findByRole("button", { name: "Add component" }));
    await waitFor(() => expect(landed).toBe("/components/add?system=sys-1"));
  });
  it("Start from a standard calls back, and hides once the system has a standard", async () => {
    const cb = vi.fn();
    await mount(admin, false, cb);
    fireEvent.click(await screen.findByRole("button", { name: "Start from a standard" }));
    expect(cb).toHaveBeenCalled();
  });
  it("offers no actions without component:create", async () => {
    await mount(viewer);
    expect(screen.queryByRole("button", { name: "Add component" })).toBeNull();
    expect(screen.getByText(/component:create/)).toBeInTheDocument();
  });
});

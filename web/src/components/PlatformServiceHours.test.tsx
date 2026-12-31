import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import PlatformServiceHours from "./PlatformServiceHours";
import { reply, serve, type Req } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { SignedIn } from "../testing/signed_in";
import type { Me } from "../lib/auth";

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const reader: Me = { user: { id: "u-r", kind: "person" }, person: { username: "r" }, permissions: ["*:read", "platform:read"], fleet_permissions: ["*:read", "platform:read"], grants: [{ role: "viewer", scope_kind: "all" }] };
// Holds the update on one location's tree only: platform:update is theirs, the reach is not.
const scoped: Me = { user: { id: "u-s", kind: "person" }, person: { username: "s" }, permissions: [">"], fleet_permissions: ["*:read", "platform:read"], grants: [{ role: "owner", scope_kind: "location", scope_id: "loc-1" }, { role: "viewer", scope_kind: "all" }] };

const days = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"];
const always = { id: uuidFor("ps-always"), name: "always", label: "Always", namespace: "builtin", official: true, time_zone: "UTC", dates: [], weekly: Object.fromEntries(days.map((d) => [d, [{ from: "00:00", to: "24:00" }]])) };
const work = { id: uuidFor("ps-work"), name: "work-hours", label: "Work hours", namespace: "local", official: false, time_zone: "America/Denver", dates: [], weekly: Object.fromEntries(days.slice(0, 5).map((d) => [d, [{ from: "08:00", to: "17:00" }]])) };
const ref = (s: typeof always) => ({ id: s.id, name: s.name, label: s.label });

function mount(me: Me, opts: { fail?: boolean; editing?: boolean } = {}) {
  let current = always;
  const server = serve({
    "/auth/me": me,
    "/schedules": { schedules: [always, work] },
    "/platform/service-hours": () => (opts.fail ? reply({ status: 500, title: "Internal Server Error" }, 500) : { id: "a1", owner_kind: "platform", schedule: ref(current) }),
    "PUT /platform/service-hours": (req: Req) => {
      current = (req.body as { schedule: string }).schedule === "work-hours" ? work : always;
      return { id: "a1", owner_kind: "platform", schedule: ref(current) };
    },
  });
  render(() => <SignedIn><PlatformServiceHours editing={opts.editing ?? true} /></SignedIn>);
  return server;
}

describe("PlatformServiceHours", () => {
  it("names the platform's schedule, its hours and its zone", async () => {
    const server = mount(reader);
    await server.settle();
    await waitFor(() => expect(screen.getByTestId("platform-service-hours-name").textContent).toBe("Always"));
    expect(screen.getByTestId("platform-service-hours-hours").textContent).toBe("Every day, all day");
    expect(screen.getByTestId("platform-service-hours-zone").textContent).toBe("UTC");
    expect(screen.queryByLabelText("Service hours")).toBeNull();
  });

  it("lets a person who may set it pick another and then names it", async () => {
    const server = mount(owner);
    await server.settle();
    await waitFor(() => expect(screen.getByLabelText("Service hours")).toBeTruthy());
    fireEvent.change(screen.getByLabelText("Service hours"), { target: { value: "work-hours" } });
    fireEvent.click(screen.getByRole("button", { name: "Set schedule" }));
    await server.settle();
    expect(server.callsTo("PUT", "/platform/service-hours")[0].body).toEqual({ schedule: "work-hours" });
    await waitFor(() => expect(screen.getByTestId("platform-service-hours-name").textContent).toBe("Work hours"));
    expect(screen.getByTestId("platform-service-hours-hours").textContent).toBe("Mon to Fri 08:00 to 17:00");
  });

  it("shows no picker until the page is being edited", async () => {
    const server = mount(owner, { editing: false });
    await server.settle();
    await waitFor(() => expect(screen.getByTestId("platform-service-hours-name")).toBeTruthy());
    expect(screen.queryByLabelText("Service hours")).toBeNull();
  });

  it("offers no picker when the grant does not reach the whole install", async () => {
    const server = mount(scoped);
    await server.settle();
    await waitFor(() => expect(screen.getByTestId("platform-service-hours-name")).toBeTruthy());
    expect(screen.queryByLabelText("Service hours")).toBeNull();
  });

  it("asks nothing of the server and shows nothing to a person who may not read it", async () => {
    const server = mount({ ...reader, permissions: ["*:read"], fleet_permissions: ["*:read"] });
    await server.settle();
    expect(server.callsTo("GET", "/platform/service-hours")).toHaveLength(0);
    expect(screen.queryByTestId("platform-service-hours")).toBeNull();
  });

  it("asks nothing and shows nothing to a person whose platform read is at one location", async () => {
    const server = mount({ ...scoped, fleet_permissions: [] });
    await server.settle();
    expect(server.callsTo("GET", "/platform/service-hours")).toHaveLength(0);
    expect(screen.queryByTestId("platform-service-hours")).toBeNull();
  });

  it("says it could not be read when the read fails", async () => {
    const server = mount(owner, { fail: true });
    await server.settle();
    await waitFor(() => expect(screen.getByTestId("platform-service-hours-unread").textContent).toContain("Could not load service hours"));
  });
});

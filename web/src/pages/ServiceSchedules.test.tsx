import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import ServiceSchedules from "./ServiceSchedules";
import { type Me } from "../lib/auth";
import { reply, serve, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { uuidFor } from "../lib/testids";

// The service schedules page (#4172): the named hours a location or a system is
// in service. A row is the schedule's hours in a line, its zone and its origin; an
// operator schedule is created, edited and deleted here, the shipped Always is
// read-only, and a write is judged on an all-scope grant.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };

const all = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"];
const ALWAYS = { id: uuidFor("sst-s1"), name: "always", label: "Always", namespace: "builtin", official: true, time_zone: "UTC", dates: [], weekly: Object.fromEntries(all.map((d) => [d, [{ from: "00:00", to: "24:00" }]])) };
const CAMPUS = {
  id: uuidFor("sst-s2"), name: "campus-hours", label: "Campus hours", namespace: "local", official: false, time_zone: "America/Denver",
  weekly: Object.fromEntries(all.slice(0, 5).map((d) => [d, [{ from: "07:00", to: "18:00" }]])),
  dates: [{ date: "2026-12-25" }],
};

async function mount(me: Me = owner) {
  const server = serve({
    "/auth/me": me,
    "/service-schedules": { service_schedules: [ALWAYS, CAMPUS] },
    "POST /service-schedules": (req: Req) => ({ ...CAMPUS, ...(req.body as object), id: uuidFor("sst-s3"), namespace: "local", official: false }),
    "PATCH /service-schedules/{namespace}/{name}": (req: Req) => ({ ...CAMPUS, ...(req.body as object) }),
    "DELETE /service-schedules/{namespace}/{name}": () => reply(null, 204),
  });
  const r = render(() => <SignedIn><ServiceSchedules /></SignedIn>);
  await server.settle();
  return Object.assign(r, { server });
}

const bodyRows = () => screen.getAllByRole("row").filter((r) => r.querySelector("td"));
const blade = async () =>
  waitFor(() => {
    const el = document.querySelectorAll("aside[data-blade]")[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });

describe("Service schedules page", () => {
  it("lists each schedule's hours in a line, its zone and its origin", async () => {
    await mount();
    const rows = bodyRows().map((r) => r.textContent ?? "");
    const always = rows.find((t) => t.includes("Always"))!;
    expect(always).toContain("Every day, all day");
    expect(always).toContain("UTC");
    expect(always).toContain("official");
    const campus = rows.find((t) => t.includes("Campus hours"))!;
    expect(campus).toContain("Mon to Fri 07:00 to 18:00");
    expect(campus).toContain("America/Denver");
    expect(campus).toContain("custom");
  });

  it("shows a schedule's week and its dates that differ in its blade", async () => {
    await mount();
    fireEvent.click(bodyRows().find((r) => r.textContent?.includes("Campus hours"))!.querySelector("td")!);
    const b = await blade();
    expect(within(b).getByTestId("schedule-week").textContent).toContain("Monday07:00 to 18:00");
    expect(within(b).getByTestId("schedule-week").textContent).toContain("SaturdayClosed");
    expect(within(b).getByTestId("schedule-dates").textContent).toContain("2026-12-25Closed");
  });

  it("keeps the shipped Always read-only", async () => {
    await mount();
    fireEvent.click(bodyRows().find((r) => r.textContent?.includes("Always"))!.querySelector("td")!);
    const b = await blade();
    expect(b.textContent).toContain("official");
    expect(within(b).queryByText("Delete")).toBeNull();
    expect(within(b).queryByText("Edit")).toBeNull();
  });

  it("offers New service schedule to a caller who may create one", async () => {
    await mount();
    expect(screen.getByText("New service schedule")).toBeTruthy();
  });

  it("calls the dates that differ Exceptions, and keeps the rail free of a hint beside New", async () => {
    const { server } = await mount();
    expect(screen.queryByText("What a schedule does")).toBeNull();
    fireEvent.click(screen.getByText("New service schedule"));
    await server.settle();
    expect(screen.getByText("Exceptions")).toBeTruthy();
    expect(screen.queryByText(/stretch/i)).toBeNull();
    expect(screen.queryByText("Dates that differ")).toBeNull();
  });

  it("offers no create to a reader", async () => {
    await mount(viewer);
    expect(screen.queryByText("New service schedule")).toBeNull();
  });

  it("creates a schedule from the form with its week and dates", async () => {
    const { server } = await mount();
    fireEvent.click(screen.getByText("New service schedule"));
    await server.settle();
    fireEvent.input(screen.getByPlaceholderText("campus-hours"), { target: { value: "lab-hours" } });
    fireEvent.input(screen.getByPlaceholderText("America/Denver"), { target: { value: "America/Denver" } });
    const submit = screen.getByText("Create schedule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    const week = screen.getByTestId("schedule-week-form");
    fireEvent.click(within(week).getAllByText("Add hours")[0]);
    fireEvent.click(screen.getByText("Add date"));
    await server.settle();
    fireEvent.input(screen.getByLabelText("Date"), { target: { value: "2026-12-25" } });
    fireEvent.click(submit);
    await waitFor(() => expect(server.calls.filter((c) => c.method === "POST")).toHaveLength(1));
    expect(server.calls.find((c) => c.method === "POST")!.body).toEqual({
      name: "lab-hours",
      time_zone: "America/Denver",
      weekly: { monday: [{ from: "09:00", to: "17:00" }] },
      dates: [{ date: "2026-12-25" }],
    });
  });

  it("holds the submit while the hours do not make sense", async () => {
    const { server } = await mount();
    fireEvent.click(screen.getByText("New service schedule"));
    await server.settle();
    fireEvent.input(screen.getByPlaceholderText("campus-hours"), { target: { value: "lab-hours" } });
    fireEvent.input(screen.getByPlaceholderText("America/Denver"), { target: { value: "America/Denver" } });
    fireEvent.click(within(screen.getByTestId("schedule-week-form")).getAllByText("Add hours")[0]);
    await server.settle();
    fireEvent.input(screen.getByLabelText("Monday closes"), { target: { value: "08:00" } });
    await waitFor(() => expect((screen.getByText("Create schedule").closest("button") as HTMLButtonElement).disabled).toBe(true));
    expect(screen.getByText("Closing time must be after opening time.")).toBeTruthy();
  });

  it("sends only what changed when it saves an edit", async () => {
    const { server } = await mount();
    fireEvent.click(bodyRows().find((r) => r.textContent?.includes("Campus hours"))!.querySelector("td")!);
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit").closest("button")!);
    await server.settle();
    fireEvent.input(screen.getByPlaceholderText("Campus hours"), { target: { value: "Campus" } });
    fireEvent.click(screen.getByText("Save schedule").closest("button")!);
    await waitFor(() => expect(server.calls.filter((c) => c.method === "PATCH")).toHaveLength(1));
    const patch = server.calls.find((c) => c.method === "PATCH")!;
    expect(patch.path).toMatch(/\/service-schedules\/local\/campus-hours$/);
    expect(patch.body).toEqual({ label: "Campus" });
  });
});

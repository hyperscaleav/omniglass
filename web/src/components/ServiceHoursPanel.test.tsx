import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import ServiceHoursPanel from "./ServiceHoursPanel";
import ServiceHoursLine from "./ServiceHoursLine";
import { reply, serve, type Req } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { tipOf } from "../testing/tip";

const CAMPUS = uuidFor("ss-campus");
const ROOM = uuidFor("ss-room");
const SYS = uuidFor("ss-sys");

const every = (from: string, to: string) => Object.fromEntries(["monday", "tuesday", "wednesday", "thursday", "friday"].map((d) => [d, [{ from, to }]]));
const always = { id: uuidFor("ss-always"), name: "always", label: "Always", namespace: "builtin", official: true, time_zone: "UTC", dates: [], weekly: Object.fromEntries(["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"].map((d) => [d, [{ from: "00:00", to: "24:00" }]])) };
const campusHours = { id: uuidFor("ss-ch"), name: "campus-hours", label: "Campus hours", namespace: "local", official: false, time_zone: "America/Denver", dates: [], weekly: every("07:00", "18:00") };
const ref = (s: { id: string; name: string; label?: string }) => ({ id: s.id, name: s.name, label: s.label });

const fromPlatform = {
  schedule: always, source: { kind: "platform" }, assigned_here: false,
  candidates: [{ id: "a1", band: 0, depth: 0, owner_kind: "platform", schedule: ref(always), winner: true }],
};
const fromCampus = {
  schedule: campusHours, source: { kind: "location", id: CAMPUS, name: "campus-a", label: "Campus A" }, assigned_here: false,
  candidates: [
    { id: "a2", band: 1, depth: 1, owner_kind: "location", owner_id: CAMPUS, owner_name: "campus-a", owner_label: "Campus A", schedule: ref(campusHours), winner: true },
    { id: "a1", band: 0, depth: 0, owner_kind: "platform", schedule: ref(always), winner: false },
  ],
};
const ownOnRoom = {
  schedule: always, source: { kind: "location", id: ROOM, name: "room-1", label: "Room 1" }, assigned_here: true,
  candidates: [
    { id: "a3", band: 1, depth: 0, owner_kind: "location", owner_id: ROOM, owner_name: "room-1", owner_label: "Room 1", schedule: ref(always), winner: true },
    { id: "a2", band: 1, depth: 1, owner_kind: "location", owner_id: CAMPUS, owner_name: "campus-a", owner_label: "Campus A", schedule: ref(campusHours), winner: false },
  ],
};

function mount(opts: { answer?: unknown; canEdit?: boolean; kind?: "location" | "system" } = {}) {
  const kind = opts.kind ?? "location";
  const id = kind === "location" ? ROOM : SYS;
  let answer: unknown = opts.answer ?? fromPlatform;
  const route = `/${kind}s/{name}`;
  const server = serve({
    "/schedules": { schedules: [always, campusHours] },
    [`${route}/effective-service-hours`]: () => answer,
    [`PUT ${route}/service-hours`]: (req: Req) => {
      answer = { ...ownOnRoom, schedule: (req.body as { schedule: string }).schedule === "always" ? always : campusHours };
      return reply({ id: "n" }, 200);
    },
    [`DELETE ${route}/service-hours`]: () => {
      answer = fromCampus;
      return reply(null, 204);
    },
  });
  const r = render(() => <ServiceHoursPanel kind={kind} id={id} canEdit={opts.canEdit ?? true} />);
  return { server, id, ...r };
}

describe("ServiceHoursPanel", () => {
  it("says in its hint which service hours win, and that nothing set means the platform's", async () => {
    const { server } = mount();
    await server.settle();
    const hint = await tipOf(screen.getByRole("button", { name: "More about Service hours" }));
    expect(hint).toContain("A system's own beats its location's");
    expect(hint).toContain("Nothing set means the platform's.");
  });

  it("names the schedule, its hours and its zone, and where it was set as the tip", async () => {
    const { server } = mount({ answer: fromCampus });
    await server.settle();
    const name = screen.getByTestId("service-hours-name");
    expect(name.textContent).toBe("Campus hours");
    expect(screen.getByTestId("service-hours-hours").textContent).toBe("Mon to Fri 07:00 to 18:00");
    expect(screen.getByTestId("service-hours-zone").textContent).toBe("America/Denver");
    expect(await tipOf(name)).toContain("Set at Campus A");
  });

  it("is on Always when nothing above assigns one", async () => {
    const { server } = mount();
    await server.settle();
    expect(screen.getByTestId("service-hours-name").textContent).toBe("Always");
    expect(screen.getByTestId("service-hours-hours").textContent).toBe("Every day, all day");
    expect(await tipOf(screen.getByTestId("service-hours-name"))).toContain("Set for the whole platform");
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  it("lists the assignments that reach it, the winner first, and never an owner it cannot name", async () => {
    const hidden = { ...fromCampus, source: { kind: "location" }, candidates: [{ ...fromCampus.candidates[0], owner_id: undefined, owner_name: undefined, owner_label: undefined }, fromCampus.candidates[1]] };
    const { server } = mount({ answer: hidden });
    await server.settle();
    const items = [...screen.getByTestId("service-hours-candidates").querySelectorAll("li")].map((li) => li.textContent);
    expect(items).toEqual(["A location you cannot open: Campus hours", "Platform: Always"]);
    expect(await tipOf(screen.getByTestId("service-hours-name"))).toContain("Set at a location you cannot open");
  });

  it("sets a schedule on the owner and then says it is set here", async () => {
    const { server, id } = mount({ answer: fromCampus });
    await server.settle();
    fireEvent.change(screen.getByLabelText("Service hours"), { target: { value: "always" } });
    fireEvent.click(screen.getByRole("button", { name: "Set schedule" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${id}/service-hours`)[0].body).toEqual({ schedule: "always" });
    await waitFor(() => expect(screen.getByTestId("service-hours-name").textContent).toBe("Always"));
    expect(await tipOf(screen.getByTestId("service-hours-name"))).toContain("Set at this location");
  });

  it("removes its own assignment and goes back to what is inherited", async () => {
    const { server, id } = mount({ answer: ownOnRoom });
    await server.settle();
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect(server.callsTo("DELETE", `/locations/${id}/service-hours`)).toHaveLength(1);
    await waitFor(() => expect(screen.getByTestId("service-hours-name").textContent).toBe("Campus hours"));
  });

  it("works the same on a system, and says this system when it is set there", async () => {
    const onSystem = { ...ownOnRoom, source: { kind: "system", id: SYS, name: "sys-1", label: "Sys 1" }, candidates: [{ ...ownOnRoom.candidates[0], owner_kind: "system", owner_id: SYS }] };
    const { server, id } = mount({ kind: "system", answer: onSystem });
    await server.settle();
    expect(await tipOf(screen.getByTestId("service-hours-name"))).toContain("Set on this system");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect(server.callsTo("DELETE", `/systems/${id}/service-hours`)).toHaveLength(1);
  });

  it("shows the server's refusal where the action was taken", async () => {
    const { server } = mount({ answer: ownOnRoom });
    await server.settle();
    server.set("DELETE /locations/{name}/service-hours", () => reply({ status: 403, title: "Forbidden", detail: "needs location:update on this location" }, 403));
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect((await screen.findByTestId("service-hours-error")).textContent).toBe("needs location:update on this location");
  });

  it("offers no controls to a reader who may not update it", async () => {
    const { server } = mount({ answer: fromCampus, canEdit: false });
    await server.settle();
    expect(screen.getByTestId("service-hours-name")).toBeTruthy();
    expect(screen.queryByLabelText("Service hours")).toBeNull();
    expect(screen.queryByRole("button", { name: "Set schedule" })).toBeNull();
  });
});

describe("ServiceHoursLine", () => {
  it("says it could not be read when the read fails, and does not keep saying Reading", async () => {
    const server = serve({ "/locations/{name}/effective-service-hours": () => reply({ status: 500, title: "Internal Server Error" }, 500) });
    render(() => <ServiceHoursLine kind="location" id={ROOM} />);
    await server.settle();
    await waitFor(() => expect(screen.getByTestId("service-hours-unread").textContent).toContain("Could not load service hours"));
    expect(screen.queryByText("Reading…")).toBeNull();
  });
});

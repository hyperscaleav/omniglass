import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor } from "../testing/render";
import NoSlotSystems from "./NoSlotSystems";
import OutsideSlotNotice from "./OutsideSlotNotice";
import { reply, serve } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";
import type { HealthMemberBody } from "../api/api.gen";

const room = uuidFor("boardroom");
const signage = uuidFor("signage");
const lectern = uuidFor("lectern");
const system = (id: string, name: string, label: string, actions = ["update"]) => ({ id, name, label, actions });

const world = () => {
  const members: { id: string; name: string; label: string; slot?: string }[] = [{ id: lectern, name: "lectern", label: "Lectern", slot: "mics" }];
  return serve({
    "GET /auth/me": () => ({ permissions: ["system:read,update"] }),
    "GET /systems": () => ({ systems: [system(room, "boardroom", "Boardroom"), system(signage, "signage", "Lobby Signage"), system(lectern, "lectern", "Lectern")] }),
    "GET /systems/{name}/member-systems": () => ({ system: room, members: [...members] }),
    "PUT /systems/{name}/member-systems/{member}": () => {
      members.push({ id: signage, name: "signage", label: "Lobby Signage" });
      return reply(204);
    },
    "DELETE /systems/{name}/member-systems/{member}": () => {
      members.pop();
      return reply(204);
    },
  });
};

describe("NoSlotSystems", () => {
  it("adds a system with no slot and takes it out again", async () => {
    const server = world();
    const view = render(() => <NoSlotSystems system={room} canUpdate />);
    expect(await view.findByText("None.")).toBeTruthy();
    const pick = await view.findByLabelText("System to add");
    // The one already in a slot is not offered again.
    // It is the searchable picker the slots use, since a fleet has hundreds.
    expect(await typeInPicker(pick, "")).toEqual([expect.stringContaining("Lobby Signage")]);
    await pickInPicker(pick, "Lobby Signage");
    fireEvent.click(view.getByRole("button", { name: "Add system" }));
    expect(await view.findByRole("link", { name: "Lobby Signage" })).toBeTruthy();
    const out = view.getByRole("button", { name: "Take Lobby Signage out" }) as HTMLButtonElement;
    await waitFor(() => expect(out.disabled).toBe(false));
    fireEvent.click(out);
    expect(await view.findByText("None.")).toBeTruthy();
    expect(server.calls.filter((c) => c.method !== "GET").map((c) => c.method)).toEqual(["PUT", "DELETE"]);
  });

  it("offers no change to a reader", async () => {
    world();
    const view = render(() => <NoSlotSystems system={room} canUpdate={false} />);
    expect(await view.findByText("None.")).toBeTruthy();
    expect(view.queryByLabelText("System to add")).toBeNull();
  });

  it("leaves a system out of the notice about components outside a slot", () => {
    const view = render(() => <OutsideSlotNotice members={[{ kind: "system", name: "signage", id: signage, health: "outage", outside_slot: true, alarms: [] } as HealthMemberBody]} />);
    expect(view.queryByTestId("outside-slot-notice")).toBeNull();
  });
});

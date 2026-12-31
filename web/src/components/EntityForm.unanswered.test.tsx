import { describe, expect, it } from "vitest";
import { fireEvent, flush, render, within } from "../testing/render";
import EntityForm from "./EntityForm";
import { BladesContext, createBladeController, createEditSlot, type BladeEdit } from "../lib/blades";
import type { Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";
import { reply, serve, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// A write with no answer leaves what the page holds unknown (#4439): a form or
// a Move box opened again says it is still checking, until a read made after
// the write answers.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

async function mount(key: string) {
  const id = uuidFor(`ua-${key}`);
  const roomA = uuidFor("ua-room-a");
  const roomB = uuidFor("ua-room-b");
  const row = { name: "mic", at: roomA };
  // down: the network is gone. hang: a write is stored and never answered.
  const net = { down: false, hang: false, loseNext: false, dropNext: false, hidden: false };
  const lost = (): never => {
    throw new TypeError("network error");
  };
  const write = async (apply: () => void) => {
    if (net.down) return lost();
    apply();
    if (net.hang) return new Promise<never>(() => {});
    if (net.loseNext) {
      net.loseNext = false;
      net.down = true;
      return lost();
    }
    // The answer alone is lost: the next read works.
    if (net.dropNext) {
      net.dropNext = false;
      return lost();
    }
    return {};
  };
  const server = serve({
    "/auth/me": owner,
    "/components": () => (net.down ? lost() : { components: [{ id, name: row.name, label: "Mic", product: "generic-device", location_id: row.at, actions: ["update"] }] }),
    "/components/{name}/memberships": () => (net.down ? lost() : net.hidden ? reply({ title: "Forbidden", status: 403, detail: "forbidden" }, 403) : { memberships: [] }),
    "POST /components/{name}:rename": (req: Req) => write(() => (row.name = (req.body as { name: string }).name)),
    "POST /components/{name}:move": (req: Req) => write(() => (row.at = (req.body as { location: string }).location)),
    "/systems": { systems: [] },
    "/locations": { locations: [{ id: roomA, name: "a", label: "Room A", location_type: "room", actions: [] }, { id: roomB, name: "b", label: "Room B", location_type: "room", actions: [] }] },
    "/products": { products: [] },
    "/tags": { tags: [] },
    "/endpoints": { endpoints: [] },
    "/outposts": { outposts: [] },
    ...SCHEDULE_ROUTES,
    "/severity-levels": { severity_levels: [] },
    "/components/{name}:listTags": { tags: [] },
    "/components/{name}/alarms": { alarms: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/components/{name}/effective-secrets": { secrets: [] },
    "/components/{name}/effective-tags": { tags: [] },
    "/components/{name}/effective-variables": { variables: [] },
    "/components/{name}/properties": { properties: [] },
    "/components/{name}/reachability": { component: "mic", endpoints: [] },
  });
  window.history.pushState({}, "", "/x");
  // Each call opens the form afresh, as closing a panel and opening it does.
  const open = async () => {
    let slot!: BladeEdit;
    const view = render(() => {
      slot = createEditSlot();
      return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind="component" id={id} slot={slot} host="blade" /></SignedIn></BladesContext>;
    });
    await server.settle();
    const form = await within(view.container).findByTestId("entity-form");
    const q = within(form);
    const begin = () => {
      slot.begin();
      flush();
    };
    const checking = () => q.queryByTestId("unconfirmed")?.textContent ?? "";
    const rename = async (to: string) => {
      begin();
      fireEvent.input(q.getByDisplayValue(row.name), { target: { value: to } });
      const done = slot.save().catch(() => {});
      await server.settle();
      // Boxed: a save that is never answered must not hold the test.
      return { done };
    };
    const moveBox = () => {
      fireEvent.click(q.getByRole("button", { name: "Move to..." }));
    };
    const move = async (to: string) => {
      await pickInPicker(q.getByRole("combobox", { name: "Destination" }), to);
      fireEvent.click(q.getByRole("button", { name: "Move" }));
      await server.settle();
    };
    const current = async (label: string) => {
      const input = q.getByRole("combobox", { name: "Destination" });
      return (await typeInPicker(input, label)).some((text) => text.includes("current"));
    };
    const retry = async () => {
      fireEvent.click(within(q.getByTestId("unconfirmed")).getByRole("button", { name: "Retry" }));
      await server.settle();
    };
    return { view, slot, q, begin, checking, rename, moveBox, move, current, retry };
  };
  return { net, row, open };
}

describe("a form after a save with no answer (#4439)", () => {
  it("says it could not check, holds Edit back, and shows the stored name once it reads", async () => {
    const f = await mount("same");
    const a = await f.open();
    f.net.loseNext = true;
    await a.rename("desk-mic");
    a.slot.cancel();
    flush();
    expect(a.checking()).toContain("Could not check what was saved.");
    expect(a.slot.editable()).toBe(false);
    f.net.down = false;
    await a.retry();
    expect(a.checking()).toBe("");
    expect(a.q.getByText("desk-mic")).toBeTruthy();
    expect(a.slot.editable()).toBe(true);
  });

  it("says so on a form opened again before the page can read", async () => {
    const f = await mount("again");
    const a = await f.open();
    f.net.loseNext = true;
    await a.rename("desk-mic");
    a.view.unmount();
    const b = await f.open();
    expect(b.checking()).not.toBe("");
    expect(b.slot.editable()).toBe(false);
  });

  it("says so while the save is still out", async () => {
    const f = await mount("out");
    const a = await f.open();
    f.net.hang = true;
    await a.rename("desk-mic");
    expect(a.checking()).toBe("");
    a.view.unmount();
    const b = await f.open();
    // Read again, or said to be unchecked: never the old name offered as stored.
    expect(b.checking()).toContain("Checking what was saved");
    expect(b.slot.editable()).toBe(false);
  });

  it("does not wait on systems the person may not read", async () => {
    const f = await mount("hidden");
    f.net.hidden = true;
    const a = await f.open();
    f.net.dropNext = true;
    await a.rename("desk-mic");
    expect(a.checking()).toBe("");
    a.slot.cancel();
    flush();
    expect(a.slot.editable()).toBe(true);
  });

  it("says nothing when the read after the lost answer works", async () => {
    const f = await mount("read");
    const a = await f.open();
    f.net.dropNext = true;
    await a.rename("desk-mic");
    expect(a.checking()).toBe("");
    a.slot.cancel();
    flush();
    expect(a.q.getByText("desk-mic")).toBeTruthy();
  });
});

describe("the Move box after a move with no answer (#4439)", () => {
  it("opened again, marks no place as current and says it is checking", async () => {
    const f = await mount("move");
    const a = await f.open();
    a.begin();
    a.moveBox();
    f.net.loseNext = true;
    await a.move("Room B");
    fireEvent.click(within(a.q.getByTestId("move-entity")).getByRole("button", { name: "Cancel" }));
    a.moveBox();
    expect(within(a.q.getByTestId("move-entity")).getByText(/what was saved/)).toBeTruthy();
    expect(await a.current("Room A")).toBe(false);
  });

  it("says so on the form when editing closes on a move still out", async () => {
    const f = await mount("moveout");
    const a = await f.open();
    a.begin();
    a.moveBox();
    f.net.hang = true;
    await a.move("Room B");
    a.slot.cancel();
    flush();
    expect(a.checking()).toContain("Checking what was saved");
  });

  it("marks the stored place again once a read answers", async () => {
    const f = await mount("moved");
    const a = await f.open();
    a.begin();
    a.moveBox();
    f.net.loseNext = true;
    await a.move("Room B");
    f.net.down = false;
    await a.retry();
    expect(await a.current("Room B")).toBe(true);
  });
});

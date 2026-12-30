import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, within, flush } from "../testing/render";
import EntityForm from "./EntityForm";
import { BladesContext, createBladeController, createEditSlot, type BladeEdit } from "../lib/blades";
import type { Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickInPicker } from "./ui/Picker.testkit";
import { reply, serve, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// What a component's form shows is what Save sends (#4397): a system taken off
// and put back is one chip and no change, and a move keeps the waiting system
// changes that still make sense, naming any it cannot keep.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const comp = uuidFor("ms-mic");
const names = { alpha: "Alpha", beta: "Beta", gamma: "Gamma", delta: "Delta", echo: "Echo" } as const;
type Sys = keyof typeof names;
const id = (s: Sys) => uuidFor(`ms-${s}`);
const sysOf = (uuid: string) => (Object.keys(names) as Sys[]).find((s) => id(s) === uuid)!;

// The component serves `stored`, the first of them primary. Writes change what
// the server holds, as the API does.
async function mount(stored: Sys[]) {
  let held: Sys[] = [...stored];
  let primary: Sys | undefined = stored[0];
  const writes: string[] = [];
  const member = (s: Sys) => ({ component: "mic", component_id: comp, component_health: "healthy", primary: s === primary, system: names[s], system_id: id(s), system_count: held.length });
  const server = serve({
    "/auth/me": owner,
    "/systems": { systems: (Object.keys(names) as Sys[]).map((s) => ({ id: id(s), name: names[s], label: names[s], actions: ["update"] })) },
    "/components": () => ({ components: [{ id: comp, name: "mic", label: "Mic", product: "generic-device", system_id: primary && id(primary), actions: ["update"] }] }),
    "/components/{name}/memberships": () => ({ memberships: held.map(member) }),
    "PUT /systems/{name}/members/{component}": (req: Req) => {
      const s = sysOf(req.params.name);
      writes.push(`add ${s}`);
      if (!held.includes(s)) held = [...held, s];
      primary ??= s;
      return reply(null, 204);
    },
    "DELETE /systems/{name}/members/{component}": (req: Req) => {
      const s = sysOf(req.params.name);
      writes.push(`remove ${s}`);
      held = held.filter((h) => h !== s);
      if (primary === s) primary = undefined;
      return reply(null, 204);
    },
    "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
      primary = sysOf(req.params.name);
      writes.push(`primary ${primary}`);
      return reply(null, 204);
    },
    "POST /components/{name}:move": {},
    "/systems/{name}/slots": { slots: [] },
    "/locations": { locations: [{ id: uuidFor("ms-room"), name: "room", label: "Room 9", location_type: "room", actions: ["update"] }] },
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
  let slot!: BladeEdit;
  render(() => {
    slot = createEditSlot();
    return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind="component" id={comp} slot={slot} host="blade" /></SignedIn></BladesContext>;
  });
  await server.settle();
  slot.begin();
  flush();
  const form = await screen.findByTestId("entity-form");
  await within(form).findByRole("combobox", { name: "Also serves..." });
  const primarySelect = () => within(form).getByRole("combobox", { name: "Primary system" }) as HTMLSelectElement;
  const chips = () => within(form).queryAllByRole("button", { name: /^Remove / }).map((b) => (b.closest(".badge") as HTMLElement).textContent!.trim());
  const press = (s: Sys) => fireEvent.click(within(form).getByRole("button", { name: `Remove ${names[s]}` }));
  const also = async (s: Sys) => pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), names[s]);
  const main = (s: Sys) => fireEvent.change(primarySelect(), { target: { value: id(s) } });
  const move = async (to: Sys | "room") => {
    fireEvent.click(within(form).getByRole("button", { name: "Move to..." }));
    if (to !== "room") fireEvent.click(within(form).getByRole("radio", { name: "Another system" }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), to === "room" ? "Room 9" : names[to]);
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await server.settle();
    writes.length = 0;
  };
  const save = async () => {
    await slot.save();
    await server.settle();
    return writes;
  };
  const note = () => within(form).queryByTestId("move-dropped")?.textContent ?? "";
  return { slot, chips, press, also, main, move, save, note, held: () => [...held].sort(), primary: () => primary };
}

describe("a system taken off and put back (#4397)", () => {
  it("shows once, is no change, and Save sends nothing", async () => {
    const f = await mount(["alpha", "beta"]);
    f.press("beta");
    await f.also("beta");
    expect(f.chips()).toEqual(["Alphaprimary", "Beta"]);
    expect(f.slot.dirty()).toBe(false);
    expect(await f.save()).toEqual([]);
  });

  it("then taken off again is gone from the form and from what Save keeps", async () => {
    const f = await mount(["alpha", "beta"]);
    f.press("beta");
    await f.also("beta");
    f.press("beta");
    expect(f.chips()).toEqual(["Alphaprimary"]);
    expect(await f.save()).toEqual(["remove beta"]);
  });

  it("keeps the role of primary it had been given", async () => {
    const f = await mount(["alpha", "beta"]);
    f.main("beta");
    f.press("beta");
    await f.also("beta");
    expect(f.chips()).toEqual(["Alpha", "Betaprimary"]);
    expect(await f.save()).toEqual(["primary beta"]);
  });
});

describe("waiting system changes across a move (#4397)", () => {
  it("a location move keeps every one of them", async () => {
    const f = await mount(["alpha", "delta"]);
    await f.also("echo");
    f.press("delta");
    f.main("echo");
    await f.move("room");
    expect(f.chips()).toEqual(["Alpha", "Echoprimarynew"]);
    expect(f.note()).toBe("");
    await f.save();
    expect({ held: f.held(), primary: f.primary() }).toEqual({ held: ["alpha", "echo"], primary: "echo" });
  });

  it("a system move keeps the add and the removal", async () => {
    const f = await mount(["alpha", "delta"]);
    await f.also("echo");
    f.press("delta");
    await f.move("beta");
    expect(f.chips()).toEqual(["Betaprimary", "Echonew"]);
    expect(f.note()).toBe("");
    expect(await f.save()).toEqual(["add echo", "remove delta"]);
    expect({ held: f.held(), primary: f.primary() }).toEqual({ held: ["beta", "echo"], primary: "beta" });
  });

  it("names a removal of the system moved into", async () => {
    const f = await mount(["alpha", "delta"]);
    f.press("delta");
    await f.move("delta");
    expect(f.note()).toBe("Dropped by the move: removing Delta.");
    expect(f.chips()).toEqual(["Deltaprimary"]);
    expect(await f.save()).toEqual([]);
  });

  it("names a choice of primary the move replaced, and keeps the add", async () => {
    const f = await mount(["alpha", "delta"]);
    await f.also("echo");
    f.main("echo");
    await f.move("beta");
    expect(f.note()).toBe("Dropped by the move: making Echo primary.");
    expect(f.chips()).toEqual(["Delta", "Betaprimary", "Echonew"]);
    expect(await f.save()).toEqual(["add echo"]);
  });

  it("says nothing when the move did what was waiting", async () => {
    const f = await mount(["alpha", "delta"]);
    await f.also("beta");
    f.main("beta");
    f.press("alpha");
    await f.move("beta");
    expect(f.note()).toBe("");
    expect(f.slot.dirty()).toBe(false);
    expect(await f.save()).toEqual([]);
  });
});

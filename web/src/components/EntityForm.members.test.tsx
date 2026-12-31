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

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const comp = uuidFor("ms-mic");
const names = { alpha: "Alpha", beta: "Beta", gamma: "Gamma", delta: "Delta", echo: "Echo" } as const;
type Sys = keyof typeof names;
const id = (s: Sys) => uuidFor(`ms-${s}`);
const sysOf = (uuid: string) => (Object.keys(names) as Sys[]).find((s) => id(s) === uuid)!;

// The component serves `stored`, the first of them primary. Writes change what
// the server holds, as the API does.
// `locked` are systems the person may see but not change (#4485).
async function mount(stored: Sys[], locked: Sys[] = []) {
  const shut = new Set<Sys>(locked);
  let held: Sys[] = [...stored];
  let primary: Sys | undefined = stored[0];
  const writes: string[] = [];
  // What someone else does before the next read of the memberships.
  let meanwhile: (() => void) | undefined;
  // Writes the server refuses once, by the words they are recorded under.
  const refuse = new Set<string>();
  // "lost ..." never arrives, so no answer comes back.
  const refused = (what: string) => {
    if (shut.has(what.split(" ")[1] as Sys)) return reply({ detail: "forbidden" }, 403);
    if (refuse.delete(`lost ${what}`)) throw new TypeError("network error");
    return refuse.delete(what) ? reply({ detail: "Not now." }, 409) : undefined;
  };
  const promoteSole = () => { if (primary === undefined && held.length === 1) primary = held[0]; };
  const member = (s: Sys) => ({ component: "mic", component_id: comp, component_health: "healthy", primary: s === primary, system: names[s], system_id: id(s), system_count: held.length });
  const server = serve({
    "/auth/me": owner,
    "/systems": () => ({ systems: (Object.keys(names) as Sys[]).map((s) => ({ id: id(s), name: names[s], label: names[s], actions: shut.has(s) ? [] : ["update"] })) }),
    "/components": () => ({ components: [{ id: comp, name: "mic", label: "Mic", product: "generic-device", system_id: primary && id(primary), actions: ["update"] }] }),
    "/components/{name}/memberships": () => {
      meanwhile?.();
      meanwhile = undefined;
      return refused("read") ?? { memberships: held.map(member) };
    },
    "PUT /systems/{name}/members/{component}": (req: Req) => {
      const s = sysOf(req.params.name);
      const no = refused(`add ${s}`);
      if (no) return no;
      writes.push(`add ${s}`);
      // The server's rule: only a component's first membership takes the role.
      if (!held.length) primary = s;
      if (!held.includes(s)) held = [...held, s];
      return reply(null, 204);
    },
    "DELETE /systems/{name}/members/{component}": (req: Req) => {
      const s = sysOf(req.params.name);
      const no = refused(`remove ${s}`);
      if (no) return no;
      writes.push(`remove ${s}`);
      held = held.filter((h) => h !== s);
      if (primary === s) primary = undefined;
      promoteSole();
      return reply(null, 204);
    },
    "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
      const no = refused(`primary ${sysOf(req.params.name)}`);
      if (no) return no;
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
  // Someone else takes the component out of a system.
  const takenOut = (s: Sys) => { held = held.filter((h) => h !== s); if (primary === s) primary = undefined; promoteSole(); };
  // Someone else gives the role to another system.
  const madePrimary = (s: Sys) => { if (!held.includes(s)) held = [...held, s]; primary = s; };
  // No system holds the role, as after the primary one is taken out of three.
  const noPrimary = () => { primary = undefined; };
  const beforeNextRead = (act: () => void) => { meanwhile = act; };
  const gone = () => within(form).queryByTestId("systems-gone")?.textContent ?? "";
  const primarySelect = () => within(form).getByRole("combobox", { name: "Primary system" }) as HTMLSelectElement;
  const chips = () => within(form).queryAllByRole("button", { name: /^Remove / }).map((b) => (b.closest(".badge") as HTMLElement).textContent!.trim());
  const press = (s: Sys) => fireEvent.click(within(form).getByRole("button", { name: `Remove ${names[s]}` }));
  const also = async (s: Sys) => pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), names[s]);
  const main = (s: Sys) => fireEvent.change(primarySelect(), { target: { value: id(s) } });
  const move = async (to: Sys | "room") => {
    fireEvent.click(within(form).getByRole("button", { name: "Move to..." }));
    fireEvent.click(within(form).getByRole("radio", { name: to === "room" ? "Another location" : "Another system" }));
    await pickInPicker(within(form).getByRole("combobox", { name: "Destination" }), to === "room" ? "Room 9" : names[to]);
    fireEvent.click(within(form).getByRole("button", { name: "Move" }));
    await server.settle();
    writes.length = 0;
  };
  const save = async () => {
    writes.length = 0;
    await slot.save();
    await server.settle();
    return writes;
  };
  const note = () => within(form).queryByTestId("move-dropped")?.textContent ?? "";
  const lock = (s: Sys) => void shut.add(s);
  const x = (s: Sys) => within(form).getByRole("button", { name: `Remove ${names[s]}` });
  return { slot, form, lock, x, chips, press, also, main, move, save, note, gone, takenOut, madePrimary, noPrimary, beforeNextRead, refuse, settle: () => server.settle(), held: () => [...held].sort(), primary: () => primary };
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

describe("a choice about a system that is gone (#4397)", () => {
  it("is dropped and named once the form reads the systems again, and is not sent", async () => {
    const f = await mount(["alpha", "beta"]);
    f.main("beta");
    f.takenOut("beta");
    await f.move("room");
    expect(f.chips()).toEqual(["Alphaprimary"]);
    expect(f.gone()).toContain("making Beta primary");
    expect(await f.save()).toEqual([]);
    expect(f.held()).toEqual(["alpha"]);
  });

  it("does not come back on a second Save after a refused one", async () => {
    const f = await mount(["alpha", "beta", "gamma"]);
    f.main("beta");
    f.press("gamma");
    f.takenOut("beta");
    f.refuse.add("primary beta");
    f.refuse.add("add beta");
    await expect(f.save()).rejects.toBeTruthy();
    expect(f.gone()).toContain("making Beta primary");
    f.refuse.clear();
    expect(await f.save()).toEqual(["remove gamma"]);
    expect(f.held()).toEqual(["alpha"]);
  });
});

describe("the primary the server will pick is shown (#4397)", () => {
  it("in no system, the first one added", async () => {
    const f = await mount([]);
    await f.also("alpha");
    await f.also("beta");
    expect(f.chips()).toEqual(["Alphaprimarynew", "Betanew"]);
    await f.save();
    expect(f.primary()).toBe("alpha");
  });

  it("the one added after the primary is taken off", async () => {
    const f = await mount(["alpha"]);
    f.press("alpha");
    await f.also("beta");
    expect(f.chips()).toEqual(["Betaprimarynew"]);
    await f.save();
    expect(f.primary()).toBe("beta");
  });
});

describe("what a move dropped stays said (#4397)", () => {
  for (const [step, name] of [["lost primary beta", "never made it primary"], ["remove alpha", "never left the old one"]] as const) {
    it(`through a second press of Move, when the first ${name}`, async () => {
      const f = await mount(["alpha", "beta", "gamma"]);
      f.press("beta");
      f.main("gamma");
      f.refuse.add(step);
      await f.move("beta");
      expect(f.note()).toContain("removing Beta");
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      await f.settle();
      expect(f.note()).toContain("removing Beta");
      expect(f.note()).toContain("making Gamma primary");
    });
  }

  it("not after the change is made again and stored, though the rest of that Save is refused", async () => {
    const f = await mount(["alpha", "beta", "gamma", "delta"]);
    f.main("gamma");
    await f.move("beta");
    expect(f.note()).toContain("making Gamma primary");
    f.main("gamma");
    f.press("delta");
    f.refuse.add("remove delta");
    await expect(f.save()).rejects.toBeTruthy();
    expect(f.primary()).toBe("gamma");
    expect(f.note()).toBe("");
  });

  it("until the change is made again", async () => {
    const f = await mount(["alpha", "beta"]);
    f.press("beta");
    await f.move("beta");
    expect(f.note()).toContain("removing Beta");
    f.press("beta");
    expect(f.note()).toBe("");
  });
});

// A line is shown only while what the form shows still differs from what was
// dropped, and once it stops differing it is gone for good (#4397). One test per
// cell: the change dropped, by how it stops differing.
describe("a dropped line, by how what it names comes to be", () => {
  const droppedPrimary = async () => {
    const f = await mount(["alpha", "beta"]);
    await f.also("gamma");
    f.main("gamma");
    await f.move("beta");
    expect(f.note()).toBe("Dropped by the move: making Gamma primary.");
    return f;
  };
  const droppedRemoval = async () => {
    const f = await mount(["alpha", "beta", "delta"]);
    f.press("beta");
    await f.move("beta");
    expect(f.note()).toBe("Dropped by the move: removing Beta.");
    return f;
  };

  it("primary, chosen again: gone, and stays gone after another choice", async () => {
    const f = await droppedPrimary();
    f.main("gamma");
    expect(f.note()).toBe("");
    f.main("beta");
    expect(f.note()).toBe("");
  });

  it("primary, by a later move: gone, and stays gone after moving on", async () => {
    const f = await droppedPrimary();
    await f.move("gamma");
    expect(f.note()).toBe("");
    await f.move("delta");
    expect(f.note()).toBe("");
  });

  it("primary, by someone else: gone once the form reads it", async () => {
    const f = await droppedPrimary();
    f.madePrimary("alpha");
    await f.move("room");
    expect(f.note()).toBe("Dropped by the move: making Gamma primary.");
    f.madePrimary("gamma");
    await f.move("room");
    expect(f.note()).toBe("");
  });

  it("primary, handed over by default: gone, and stays gone once taken back", async () => {
    const f = await droppedPrimary();
    f.press("beta");
    expect(f.chips()).toEqual(["Gammaprimarynew"]);
    expect(f.note()).toBe("");
    await f.also("beta");
    expect(f.note()).toBe("");
  });

  it("removal, made again: gone, and stays gone once taken back", async () => {
    const f = await droppedRemoval();
    f.press("beta");
    expect(f.note()).toBe("");
    await f.also("beta");
    expect(f.note()).toBe("");
  });

  it("removal, by a later move: gone, and stays gone after moving back", async () => {
    const f = await droppedRemoval();
    await f.move("gamma");
    expect(f.note()).toBe("");
    await f.move("beta");
    expect(f.note()).toBe("");
  });

  it("removal, by someone else: gone once the form reads it", async () => {
    const f = await droppedRemoval();
    f.takenOut("beta");
    await f.move("room");
    expect(f.note()).toBe("");
  });
});

// The lines are judged only against a list read after the move: the one from
// before it can agree with a choice the move did not keep.
describe("a dropped line and a list read before the move (#4397)", () => {
  const chosenThenHandedOver = async () => {
    const f = await mount(["alpha", "beta"]);
    f.noPrimary();
    await f.move("room");
    f.main("beta");
    f.press("alpha");
    return f;
  };

  it("keeps the line when the move gives the role elsewhere", async () => {
    const f = await chosenThenHandedOver();
    await f.move("delta");
    expect(f.note()).toBe("Dropped by the move: making Beta primary.");
  });

  it("keeps it while the list cannot be read", async () => {
    const f = await chosenThenHandedOver();
    f.refuse.add("read");
    await f.move("delta");
    expect(f.note()).toBe("Dropped by the move: making Beta primary.");
  });
});

// A half-done move takes back the removal of whatever the reread shows as
// primary, the system moved to or not, and says so (#4397).
describe("a waiting removal that a half-done move takes back (#4397)", () => {
  for (const step of ["primary gamma", "lost primary gamma", "remove alpha", "lost remove alpha"]) {
    it(`is named, when someone else made it primary and "${step}" failed`, async () => {
      const f = await mount(["alpha", "beta", "delta"]);
      f.press("delta");
      f.refuse.add(step);
      f.beforeNextRead(() => f.madePrimary("delta"));
      await f.move("gamma");
      expect(f.chips()).toContain("Deltaprimary");
      expect(f.note()).toContain("removing Delta");
      await f.save();
      expect(f.held()).toContain("delta");
    });
  }
});

// What the server has stored is no longer staged: once someone takes the
// component out of it, by a move or otherwise, Save does not add it again.
describe("a stored add is unstaged (#4397)", () => {
  const partlySaved = async (...failing: string[]) => {
    const f = await mount(["alpha", "delta"]);
    await f.also("beta");
    f.main("beta");
    f.press("delta");
    for (const step of failing) f.refuse.add(step);
    await expect(f.save()).rejects.toBeTruthy();
    await f.settle();
    return f;
  };

  it("and stays out after a move leaves it", async () => {
    const f = await partlySaved("remove delta");
    await f.move("gamma");
    expect(f.chips().join()).not.toContain("Beta");
    await f.save();
    expect(f.held()).not.toContain("beta");
  });

  for (const failing of [["remove delta"], ["primary beta"], ["lost primary beta"], ["remove delta", "read"]]) {
    it(`and is not added again after "${failing.join('" and "')}" failed`, async () => {
      const f = await partlySaved(...failing);
      await f.move("room");
      f.takenOut("beta");
      await f.move("room");
      expect(await f.save()).not.toContain("add beta");
    });
  }
});

describe("a system the person may see but not change (#4485)", () => {
  it("cannot be taken off, and the form says why in a hint", async () => {
    const f = await mount(["alpha", "beta"], ["beta"]);
    const x = f.x("beta");
    expect(x.getAttribute("aria-disabled")).toBe("true");
    fireEvent.focus(x);
    expect(await screen.findByText("Taking it off needs system:update on this system.")).toBeTruthy();
    f.press("beta");
    expect(f.chips()).toEqual(["Alphaprimary", "Beta"]);
    expect(f.x("alpha").getAttribute("aria-disabled")).toBeNull();
    expect(await f.save()).toEqual([]);
  });

  it("names the system a removal is refused for, and lets it be put back without Cancel", async () => {
    const f = await mount(["alpha", "beta"]);
    f.press("beta");
    // The right is taken away while the form is open.
    f.lock("beta");
    await expect(f.save()).rejects.toBeTruthy();
    await f.settle();
    expect(f.slot.saveError()).toContain("Beta: forbidden");
    await f.also("beta");
    expect(f.chips()).toEqual(["Alphaprimary", "Beta"]);
    expect(await f.save()).toEqual([]);
    expect(f.slot.editing()).toBe(false);
  });

  it("is not left by Move to, and the box says why", async () => {
    const f = await mount(["alpha"], ["alpha"]);
    fireEvent.click(within(f.form).getByRole("button", { name: "Move to..." }));
    fireEvent.click(within(f.form).getByRole("radio", { name: "Another system" }));
    await pickInPicker(within(f.form).getByRole("combobox", { name: "Destination" }), "Beta");
    const move = within(f.form).getByRole("button", { name: "Move" });
    expect(move.getAttribute("aria-disabled")).toBe("true");
    fireEvent.focus(move);
    expect(await screen.findByText("Moving takes it out of Alpha, which needs system:update there.")).toBeTruthy();
  });
});

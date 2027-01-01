import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";
import { reply, serve, type Req } from "../testing/server";
import MoveEntity from "./MoveEntity";
import { pickInPicker } from "./ui/Picker.testkit";
import type { Member } from "../lib/members";
import { clearToasts, toasts } from "../lib/toast";
import { createSignal, flush } from "solid-js";

// A move to another system is several calls (#4184). Refused part way, the
// panel says so, the page is read again, and Move pressed again finishes it.

afterEach(() => cleanup());

const member = (system_id: string, primary: boolean): Member => ({ component: "dsp-1", component_id: "c1", component_health: "healthy", primary, system: system_id, system_id, system_count: 2 });

describe("MoveEntity refused part way (#4184)", () => {
  it("says what was saved, reads again, and leaves the old system on the next try", async () => {
    let held = [member("sys-a", true)];
    let refuse = true;
    const server = serve({
      "/components/{name}/memberships": () => ({ memberships: held }),
      "/systems/{name}/slots": { slots: [] },
      "PUT /systems/{name}/members/{component}": (req: Req) => {
        held = [...held, member(req.params.name, false)];
        return reply(null, 204);
      },
      "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
        held = held.map((m) => ({ ...m, primary: m.system_id === req.params.name }));
        return reply(null, 204);
      },
      "DELETE /systems/{name}/members/{component}": (req: Req) => {
        if (refuse) return reply({ title: "Conflict", status: 409, detail: "it still fills a slot there" }, 409);
        held = held.filter((m) => m.system_id !== req.params.name);
        return reply(null, 204);
      },
    });
    const [members, setMembers] = createSignal(held);
    const onMoved = vi.fn(async () => void setMembers(held));
    render(() => (
      <MoveEntity kind="component" id="c1" places={[]} parents={[]} onMoved={onMoved} onPartial={onMoved} members={members()}
        systems={[{ value: "sys-a", label: "Boardroom A" }, { value: "sys-b", label: "Boardroom B" }]} />
    ));
    fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
    fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
    await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await server.settle();
    expect(screen.getByRole("alert").textContent).toBe("Saved part of the move, but the server refused the rest: Boardroom A: it still fills a slot there");
    expect(onMoved).toHaveBeenCalled();
    refuse = false;
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await waitFor(() => expect(held.map((m) => m.system_id)).toEqual(["sys-b"]));
  });

  // Nothing was stored, then someone else made another system the primary:
  // Move leaves "the one it is in now", not the one it was in at the first try.
  it("leaves the primary it is in now when the first try stored nothing", async () => {
    let held = [member("sys-a", true)];
    let refuse = true;
    const server = serve({
      "/systems/{name}/slots": { slots: [] },
      "PUT /systems/{name}/members/{component}": (req: Req) => {
        if (refuse) return reply({ title: "Conflict", status: 409, detail: "not now" }, 409);
        held = [...held, member(req.params.name, false)];
        return reply(null, 204);
      },
      "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
        held = held.map((m) => ({ ...m, primary: m.system_id === req.params.name }));
        return reply(null, 204);
      },
      "DELETE /systems/{name}/members/{component}": (req: Req) => {
        held = held.filter((m) => m.system_id !== req.params.name);
        return reply(null, 204);
      },
    });
    const [members, setMembers] = createSignal(held);
    render(() => (
      <MoveEntity kind="component" id="c1" places={[]} parents={[]} onMoved={() => {}} onPartial={() => {}} members={members()}
        systems={[{ value: "sys-b", label: "Boardroom B" }]} />
    ));
    fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
    fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
    await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Boardroom B");
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await server.settle();
    held = [member("sys-a", false), member("sys-d", true)];
    setMembers(held);
    flush();
    refuse = false;
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await waitFor(() => expect(held.map((m) => m.system_id)).toEqual(["sys-a", "sys-b"]));
  });

  // A fake of the component's memberships. `refused` names "add:sys" or
  // "remove:sys" the server will not do.
  function fleet(first: Member[]) {
    const state = { held: first, refused: new Set<string>() };
    const no = () => reply({ title: "Conflict", status: 409, detail: "not now" }, 409);
    const server = serve({
      "/components/{name}/memberships": () => ({ memberships: state.held }),
      "/systems/{name}/slots": { slots: [] },
      "PUT /systems/{name}/members/{component}": (req: Req) => {
        if (state.refused.has(`add:${req.params.name}`)) return no();
        state.held = [...state.held, member(req.params.name, false)];
        return reply(null, 204);
      },
      "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
        state.held = state.held.map((m) => ({ ...m, primary: m.system_id === req.params.name }));
        return reply(null, 204);
      },
      "DELETE /systems/{name}/members/{component}": (req: Req) => {
        if (state.refused.has(`remove:${req.params.name}`)) return no();
        state.held = state.held.filter((m) => m.system_id !== req.params.name);
        return reply(null, 204);
      },
    });
    const [members, setMembers] = createSignal(state.held);
    const reread = () => void setMembers(state.held);
    render(() => (
      <MoveEntity kind="component" id="c1" places={[]} parents={[]} onMoved={reread} onPartial={reread} members={members()}
        systems={[{ value: "sys-a", label: "Room A" }, { value: "sys-b", label: "Room B" }, { value: "sys-c", label: "Room C" }]} />
    ));
    const ids = () => state.held.map((m) => m.system_id).sort();
    const move = async (to?: string) => {
      if (to) await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), to);
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      await server.settle();
    };
    const openPanel = () => {
      fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
      fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
    };
    openPanel();
    return { state, server, ids, move, openPanel };
  }

  it("a half-done move, then a different system, leaves both the old ones", async () => {
    const f = fleet([member("sys-a", true)]);
    f.state.refused.add("remove:sys-a");
    await f.move("Room B");
    f.state.refused.clear();
    await f.move("Room C");
    await waitFor(() => expect(f.ids()).toEqual(["sys-c"]));
  });

  it("keeps a system it also served before the move started", async () => {
    const f = fleet([member("sys-a", true), member("sys-b", false)]);
    f.state.refused.add("remove:sys-a");
    await f.move("Room B");
    f.state.refused.clear();
    await f.move("Room C");
    await waitFor(() => expect(f.ids()).toEqual(["sys-b", "sys-c"]));
  });

  it("can pick the half-moved system again after another is refused", async () => {
    const f = fleet([member("sys-a", true)]);
    f.state.refused.add("remove:sys-a");
    await f.move("Room B");
    f.state.refused.add("add:sys-c");
    await f.move("Room C");
    f.state.refused.clear();
    await f.move("Room B");
    await waitFor(() => expect(f.ids()).toEqual(["sys-b"]));
  });

  for (const how of ["the panel is cancelled", "the form is left"]) {
    it(`says a refusal that lands after ${how}`, async () => {
      clearToasts();
      const f = fleet([member("sys-a", true)]);
      f.state.refused.add("remove:sys-a");
      await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Room B");
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      if (how === "the form is left") cleanup();
      else fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(toasts().map((t) => t.title)).toEqual(["Part of your change was saved."]));
    });
  }
});

// A write with no answer leaves the memberships unknown until a read made
// after it works (#4184).
function dropping(first: Member[]) {
  const state = { held: first, down: false, dropAt: "", gate: undefined as Promise<void> | undefined };
  const lost = (): never => {
    throw new TypeError("network error");
  };
  const act = (what: string, apply: () => void) => {
    if (state.down) return lost();
    apply();
    if (state.dropAt === what) {
      state.dropAt = "";
      state.down = true;
      return lost();
    }
    return reply(null, 204);
  };
  const server = serve({
    "/systems/{name}/slots": { slots: [] },
    "/components/{name}/memberships": () => (state.down ? lost() : { memberships: state.held }),
    "PUT /systems/{name}/members/{component}": async (req: Req) => {
      await state.gate;
      return act(`add:${req.params.name}`, () => (state.held = [...state.held.filter((m) => m.system_id !== req.params.name), member(req.params.name, false)]));
    },
    "POST /systems/{name}/members/{component}:setPrimary": (req: Req) =>
      act(`primary:${req.params.name}`, () => (state.held = state.held.map((m) => ({ ...m, primary: m.system_id === req.params.name })))),
    "DELETE /systems/{name}/members/{component}": (req: Req) =>
      act(`remove:${req.params.name}`, () => (state.held = state.held.filter((m) => m.system_id !== req.params.name))),
  });
  // The page never manages to read again: it keeps what it opened with.
  render(() => (
    <MoveEntity kind="component" id="c1" places={[]} parents={[]} onMoved={() => {}} onPartial={() => {}} members={first}
      systems={[{ value: "sys-a", label: "Room A" }, { value: "sys-b", label: "Room B" }, { value: "sys-c", label: "Room C" }, { value: "sys-d", label: "Room D" }]} />
  ));
  const ids = () => state.held.map((m) => m.system_id).sort();
  const open = () => {
    fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
    fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
  };
  const move = async (to?: string) => {
    if (to) await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), to);
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await server.settle();
  };
  open();
  return { state, server, ids, open, move };
}

describe("MoveEntity after a lost answer (#4184)", () => {
  for (const at of ["add:sys-b", "primary:sys-b"]) {
    for (const [then, want] of [["Room C", ["sys-c", "sys-d"]], ["Room A", ["sys-a", "sys-d"]]] as const) {
      it(`lost at ${at}, then ${then}, leaves the one it half joined`, async () => {
        const f = dropping([member("sys-a", true), member("sys-d", false)]);
        f.state.dropAt = at;
        await f.move("Room B");
        await f.move(then);
        expect(screen.queryByText(/^Moved to/)).toBeNull();
        expect(screen.getByRole("alert").textContent).toMatch(/could not be reached/i);
        f.state.down = false;
        await f.move();
        expect(f.ids()).toEqual(want);
        expect(screen.getByText(`Moved to ${then}.`)).toBeTruthy();
      });
    }
  }

  it("a finished move that was cancelled leaves the box opened again alone", async () => {
    clearToasts();
    let release!: () => void;
    const f = dropping([member("sys-a", true)]);
    f.state.gate = new Promise<void>((r) => (release = r));
    await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Room B");
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    f.open();
    await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Room C");
    release();
    await waitFor(() => expect(f.ids()).toEqual(["sys-b"]));
    await f.server.settle();
    expect((screen.getByRole("combobox", { name: "Destination" }) as HTMLInputElement).value).toBe("Room C");
    expect(screen.queryByText(/^Moved to/)).toBeNull();
    expect(toasts().map((t) => t.title)).toEqual(["Your save went through."]);
  });
});

// The page may not have read the move it lost, so the place it shows is not
// known to be the current one (#4184).
it("can move back after a lost answer to a move to another location (#4184)", async () => {
  let at = "loc-a";
  let lose = true;
  const server = serve({
    "POST /components/{name}:move": (req: Req) => {
      at = (req.body as { location: string }).location;
      if (lose) {
        lose = false;
        throw new TypeError("network error");
      }
      return {};
    },
  });
  render(() => (
    <MoveEntity kind="component" id="c1" currentPlace="loc-a" places={[{ value: "loc-a", label: "Floor 1" }, { value: "loc-b", label: "Floor 2" }]} parents={[]} onMoved={() => {}} onPartial={() => {}} />
  ));
  fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
  const move = async (to: string) => {
    await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), to);
    fireEvent.click(screen.getByRole("button", { name: "Move" }));
    await server.settle();
  };
  await move("Floor 2");
  await move("Floor 1");
  expect(at).toBe("loc-a");
});

// A place or parent move owes no system anything (#4184).
for (const [what, to] of [["Another location", "Floor 2"], ["Under a component", "Rack"]] as const) {
  it(`a lost answer to "${what}" does not stop a move to another system (#4184)`, async () => {
    let held = [member("sys-a", true)];
    const server = serve({
      "POST /components/{name}:move": () => {
        throw new TypeError("network error");
      },
      "/components/{name}/memberships": () => ({ memberships: held }),
      "/systems/{name}/slots": (req: Req) => (req.params.name.startsWith("sys-") ? { slots: [] } : reply({ title: "Not Found", status: 404, detail: "system not found" }, 404)),
      "PUT /systems/{name}/members/{component}": (req: Req) => {
        held = [...held, member(req.params.name, false)];
        return reply(null, 204);
      },
      "POST /systems/{name}/members/{component}:setPrimary": (req: Req) => {
        held = held.map((m) => ({ ...m, primary: m.system_id === req.params.name }));
        return reply(null, 204);
      },
      "DELETE /systems/{name}/members/{component}": (req: Req) => {
        held = held.filter((m) => m.system_id !== req.params.name);
        return reply(null, 204);
      },
    });
    render(() => (
      <MoveEntity kind="component" id="c1" places={[{ value: "loc-b", label: "Floor 2" }]} parents={[{ value: "rack", label: "Rack" }]}
        onMoved={() => {}} onPartial={() => {}} members={held} systems={[{ value: "sys-b", label: "Room B" }]} />
    ));
    fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
    const move = async (mode: string, dest: string) => {
      fireEvent.click(screen.getByRole("radio", { name: mode }));
      await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), dest);
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      await server.settle();
    };
    await move(what, to);
    await move("Another system", "Room B");
    expect(held.map((m) => m.system_id)).toEqual(["sys-b"]);
  });
}

describe("the Destination box while the page reads again (#4184)", () => {
  it("keeps what is being typed", async () => {
    const rooms = () => [{ value: "loc-a", label: "Attic" }, { value: "loc-b", label: "Basement" }];
    const [places, setPlaces] = createSignal(rooms());
    serve({ "/systems": { systems: [] }, "/systems/{name}/member-systems": { members: [] } });
    render(() => <MoveEntity kind="system" id="s1" places={places()} parents={[]} onMoved={() => {}} onPartial={() => {}} />);
    fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
    const box = () => screen.getByRole("combobox", { name: "Destination" }) as HTMLInputElement;
    await pickInPicker(box(), "Attic");
    fireEvent.input(box(), { target: { value: "Base" } });
    // The same places, read again.
    setPlaces(rooms());
    flush();
    await new Promise((r) => setTimeout(r));
    expect(box().value).toBe("Base");
  });
});

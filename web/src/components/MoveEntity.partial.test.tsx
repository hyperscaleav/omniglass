import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";
import { reply, serve, type Req } from "../testing/server";
import MoveEntity from "./MoveEntity";
import { pickInPicker } from "./ui/Picker.testkit";
import type { Member } from "../lib/members";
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
    expect(screen.getByRole("alert").textContent).toBe("Saved part of the move, but the server refused the rest: it still fills a slot there");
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
});

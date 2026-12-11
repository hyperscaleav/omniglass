import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import PlacementPanel from "./PlacementPanel";
import { reply, serve, type Req } from "../testing/server";
import type { OutpostBindingBody } from "../api/api.gen";
import { uuidFor } from "../lib/testids";

const CAMPUS = uuidFor("pp-campus");
const ROOM = uuidFor("pp-room");

// #3514: a location or a component names the outpost that collects what is under
// it. The panel says who collects and where that was set, and lets an editor set,
// change or remove the binding on this owner.

const locations = [
  { id: CAMPUS, name: "campus-a", label: "Campus A", location_type: "site" },
  { id: ROOM, name: "room-1", label: "Room 1", location_type: "space", parent_id: CAMPUS },
];
const outposts = { outposts: [{ name: "outpost-a", enrolled: true }, { name: "outpost-b", enrolled: true }] };

const campusBinding = { id: "b1", owner_kind: "location", owner_id: CAMPUS, owner_name: "campus-a", outpost: "outpost-a" } as OutpostBindingBody;

function mountLocation(opts: { bindings?: OutpostBindingBody[]; canEdit?: boolean; id?: string } = {}) {
  let bindings = opts.bindings ?? [];
  const server = serve({
    "/locations": { locations },
    "/outposts": outposts,
    "/outpost-bindings": () => ({ bindings }),
    "PUT /locations/{name}/outpost-binding": (req: Req) => {
      const body = req.body as { outpost?: string; server_collects?: boolean };
      const b = { id: "new", owner_kind: "location", owner_id: req.params.name, owner_name: "room-1", outpost: body.outpost } as OutpostBindingBody;
      bindings = [...bindings.filter((x) => x.owner_id !== req.params.name), b];
      return b;
    },
    "DELETE /locations/{name}/outpost-binding": (req: Req) => {
      bindings = bindings.filter((x) => x.owner_id !== req.params.name);
      return reply(null, 204);
    },
  });
  const r = render(() => <PlacementPanel kind="location" id={opts.id ?? ROOM} canEdit={opts.canEdit ?? true} />);
  return { server, ...r };
}

describe("PlacementPanel on a location", () => {
  it("says what an unbound location inherits and where it was set", async () => {
    const { server } = mountLocation({ bindings: [campusBinding] });
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by outpost-a, set at the location campus-a");
  });

  it("says the server collects, by default, with nothing bound", async () => {
    const { server } = mountLocation();
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by the server (the default)");
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  it("sets an outpost on the location and then says it is set here", async () => {
    const { server } = mountLocation({ bindings: [campusBinding] });
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${ROOM}/outpost-binding`)[0].body).toEqual({ outpost: "outpost-b" });
    await waitFor(() => expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by outpost-b, set at this location"));
  });

  it("sets the server with its own field", async () => {
    const { server } = mountLocation({ bindings: [campusBinding] });
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "@server" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${ROOM}/outpost-binding`)[0].body).toEqual({ server_collects: true });
  });

  it("removes its own binding and goes back to what is inherited", async () => {
    const own = { id: "b2", owner_kind: "location", owner_id: ROOM, owner_name: "room-1", outpost: "outpost-b" } as OutpostBindingBody;
    const { server } = mountLocation({ bindings: [campusBinding, own] });
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by outpost-b, set at this location");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect(server.callsTo("DELETE", `/locations/${ROOM}/outpost-binding`)).toHaveLength(1);
    await waitFor(() => expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by outpost-a, set at the location campus-a"));
  });

  it("offers no controls to a reader who may not update it", async () => {
    const { server } = mountLocation({ bindings: [campusBinding], canEdit: false });
    await server.settle();
    expect(screen.getByTestId("placement-phrase")).toBeTruthy();
    expect(screen.queryByLabelText("Outpost")).toBeNull();
    expect(screen.queryByRole("button", { name: "Set outpost" })).toBeNull();
  });
});

describe("PlacementPanel on a component", () => {
  const placement = { outpost: "outpost-a", source: "location", source_id: CAMPUS, source_name: "Campus A" };
  function mountComponent(canEdit = true) {
    const server = serve({
      "/outposts": outposts,
      "/components/{name}/effective-placement": {
        placement,
        candidates: [{ id: "b1", band: 1, depth: 1, owner_kind: "location", owner_id: CAMPUS, owner_name: "Campus A", outpost: "outpost-a", winner: true }],
      },
      "PUT /components/{name}/outpost-binding": { id: "b9", owner_kind: "component", owner_id: "c1", outpost: "outpost-b" },
    });
    const r = render(() => <PlacementPanel kind="component" id="c1" canEdit={canEdit} />);
    return { server, ...r };
  }

  it("shows the inherited source in plain words", async () => {
    const { server } = mountComponent();
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("Collected by outpost-a, set at the location Campus A");
  });

  it("sets an outpost on the component", async () => {
    const { server } = mountComponent();
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", "/components/c1/outpost-binding")[0].body).toEqual({ outpost: "outpost-b" });
  });

  it("offers no controls without the permission", async () => {
    const { server } = mountComponent(false);
    await server.settle();
    expect(screen.queryByLabelText("Outpost")).toBeNull();
  });
});

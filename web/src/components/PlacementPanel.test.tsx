import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import PlacementPanel from "./PlacementPanel";
import PlacementLine from "./PlacementLine";
import { reply, serve, type Req } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { tipOf } from "../testing/tip";
import { type Me } from "../lib/auth";

const CAMPUS = uuidFor("pp-campus");
const ROOM = uuidFor("pp-room");
const CODEC = uuidFor("pp-codec");

// #3514: the Configure picker says who collects and where that was set, and lets
// an editor set, change or remove the binding on this owner. The line reads it
// from the server and names the owner by its display name.

const locations = [
  { id: CAMPUS, name: "campus-a", label: "Campus A", location_type: "site" },
  { id: ROOM, name: "room-1", label: "Room 1", location_type: "space", parent_id: CAMPUS },
];
const outposts = { outposts: [{ name: "outpost-a", enrolled: true }, { name: "outpost-b", enrolled: true }] };

const inheritedFromCampus = {
  placement: { outpost: "outpost-a", source: "location", source_id: CAMPUS, source_name: "campus-a", source_label: "Campus A" },
  candidates: [{ id: "b1", band: 1, depth: 1, owner_kind: "location", owner_id: CAMPUS, owner_name: "campus-a", owner_label: "Campus A", outpost: "outpost-a", winner: true }],
};
const ownBinding = {
  placement: { outpost: "outpost-b", source: "location", source_id: ROOM, source_name: "room-1" },
  candidates: [
    { id: "b2", band: 1, depth: 0, owner_kind: "location", owner_id: ROOM, owner_name: "room-1", outpost: "outpost-b", winner: true },
    { id: "b1", band: 1, depth: 1, owner_kind: "location", owner_id: CAMPUS, owner_name: "campus-a", outpost: "outpost-a", winner: false },
  ],
};

// The outposts list takes a fleet-wide grant (#4376).
const person = (fleet: string[]): Me => ({ user: { id: "u1", kind: "person" }, person: { username: "p" }, permissions: ["*:read", "location:update"], fleet_permissions: fleet, grants: [] });

function mountLocation(opts: { answer?: unknown; canEdit?: boolean; as?: Me } = {}) {
  let answer: unknown = opts.answer ?? { placement: { source: "default" }, candidates: [] };
  const server = serve({
    "/auth/me": opts.as ?? person(["*:read"]),
    "/locations": { locations },
    "/outposts": outposts,
    "/locations/{name}/effective-placement": () => answer,
    "PUT /locations/{name}/outpost-binding": (req: Req) => {
      const body = req.body as { outpost?: string };
      answer = { placement: { outpost: body.outpost, source: "location", source_id: ROOM, source_name: "room-1" }, candidates: [{ id: "n", band: 1, depth: 0, owner_kind: "location", owner_id: ROOM, outpost: body.outpost, winner: true }] };
      return { id: "n", owner_kind: "location", owner_id: ROOM, outpost: body.outpost };
    },
    "DELETE /locations/{name}/outpost-binding": () => {
      answer = inheritedFromCampus;
      return reply(null, 204);
    },
  });
  const r = render(() => <PlacementPanel kind="location" id={ROOM} canEdit={opts.canEdit ?? true} />);
  return { server, ...r };
}

describe("PlacementPanel on a location", () => {
  it("asks for no outpost list when the editor has no fleet-wide outpost read", async () => {
    const { server } = mountLocation({ as: person([]) });
    await server.settle();
    expect(server.callsTo("GET", "/outposts")).toEqual([]);
    expect(screen.getByLabelText("Outpost")).toBeTruthy();
  });

  it("says what an unbound location inherits, by the owner's display name", async () => {
    const { server } = mountLocation({ answer: inheritedFromCampus });
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("outpost-a");
  });

  it("says the server collects, by default, with nothing bound", async () => {
    const { server } = mountLocation();
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("The server");
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  it("sets an outpost on the location and then says it is set here", async () => {
    const { server } = mountLocation({ answer: inheritedFromCampus });
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${ROOM}/outpost-binding`)[0].body).toEqual({ outpost: "outpost-b" });
    await waitFor(() => expect(screen.getByTestId("placement-phrase").textContent).toBe("outpost-b"));
  });

  it("sets the server with its own field", async () => {
    const { server } = mountLocation({ answer: inheritedFromCampus });
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "@server" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${ROOM}/outpost-binding`)[0].body).toEqual({ server_collects: true });
  });

  it("removes its own binding and goes back to what is inherited", async () => {
    const { server } = mountLocation({ answer: ownBinding });
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("outpost-b");
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect(server.callsTo("DELETE", `/locations/${ROOM}/outpost-binding`)).toHaveLength(1);
    await waitFor(() => expect(screen.getByTestId("placement-phrase").textContent).toBe("outpost-a"));
  });

  it("shows the server's refusal when removing needs secret:bind", async () => {
    const { server } = mountLocation({ answer: ownBinding });
    await server.settle();
    const refusal = "Moving these endpoints to another collector needs secret:bind: the endpoint ping holds the secret lab-key.";
    server.set("DELETE /locations/{name}/outpost-binding", () => reply({ status: 403, title: "Forbidden", detail: refusal }, 403));
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await server.settle();
    expect((await screen.findByTestId("placement-error")).textContent).toBe(refusal);
  });

  it("offers no controls to a reader who may not update it", async () => {
    const { server } = mountLocation({ answer: inheritedFromCampus, canEdit: false });
    await server.settle();
    expect(screen.getByTestId("placement-phrase")).toBeTruthy();
    expect(screen.queryByLabelText("Outpost")).toBeNull();
    expect(screen.queryByRole("button", { name: "Set outpost" })).toBeNull();
  });
});

describe("PlacementPanel on a component", () => {
  function mountComponent(canEdit = true) {
    const server = serve({
      "/auth/me": person(["*:read"]),
      "/outposts": outposts,
      "/locations": { locations },
      "/components/{name}/effective-placement": inheritedFromCampus,
      "PUT /components/{name}/outpost-binding": { id: "b9", owner_kind: "component", owner_id: CODEC, outpost: "outpost-b" },
    });
    const r = render(() => <PlacementPanel kind="component" id={CODEC} canEdit={canEdit} />);
    return { server, ...r };
  }

  it("shows the inherited source in plain words", async () => {
    const { server } = mountComponent();
    await server.settle();
    expect(screen.getByTestId("placement-phrase").textContent).toBe("outpost-a");
  });

  it("sets an outpost on the component", async () => {
    const { server } = mountComponent();
    await server.settle();
    fireEvent.change(screen.getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(screen.getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/components/${CODEC}/outpost-binding`)[0].body).toEqual({ outpost: "outpost-b" });
  });

  it("offers no controls without the permission", async () => {
    const { server } = mountComponent(false);
    await server.settle();
    expect(screen.queryByLabelText("Outpost")).toBeNull();
  });
});

describe("PlacementLine", () => {
  it("shows the name alone and says where it was set in a tooltip", async () => {
    const server = serve({ "/components/{name}/effective-placement": inheritedFromCampus });
    render(() => <PlacementLine kind="component" id={CODEC} />);
    await server.settle();
    const name = screen.getByTestId("placement-phrase");
    expect(name.textContent).toBe("outpost-a");
    expect(await tipOf(name)).toBe("Set at Campus A");
  });

  it("calls the server the default when nothing is bound", async () => {
    const server = serve({ "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] } });
    render(() => <PlacementLine kind="component" id={CODEC} />);
    await server.settle();
    const name = screen.getByTestId("placement-phrase");
    expect(name.textContent).toBe("The server");
    expect(await tipOf(name)).toBe("The default");
  });
});

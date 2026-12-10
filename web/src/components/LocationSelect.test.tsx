import { describe, it, expect } from "vitest";
import { createSignal } from "solid-js";
import { render, screen, waitFor } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import LocationSelect from "./LocationSelect";
import { type Location } from "../lib/locations";
import { type LocationType } from "../lib/location_types";
import { uuidFor } from "../lib/testids";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { openTree, pickTree, treeOptions } from "./TreeSelect.testkit";

const types = [
  { name: "campus", allowed_parent_types: [] },
  { name: "building", allowed_parent_types: ["campus"] },
  { name: "room", allowed_parent_types: ["building"] },
] as unknown as LocationType[];
const locs = [
  { id: uuidFor("r1"), name: "board", label: "Boardroom", location_type: "room", parent_id: uuidFor("b1"), path: "hq.b1.board" },
  { id: uuidFor("b1"), name: "b1", label: "Building 1", location_type: "building", parent_id: uuidFor("c1"), path: "hq.b1" },
  { id: uuidFor("c1"), name: "hq", label: "HQ", location_type: "campus", path: "hq" },
] as Location[];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

async function mount(ui: () => import("@solidjs/web").JSX.Element, seed = true, me: Me = owner) {
  const server = serve({
    "/auth/me": me,
    "/locations": { locations: seed ? locs : [] },
    "/location-types": { location_types: seed ? types : [] },
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  render(() => <QueryClientProvider client={qc}>{ui()}</QueryClientProvider>);
  await server.settle();
  return { qc, server };
}
const trigger = () => screen.getByRole("button") as HTMLElement;

describe("LocationSelect", () => {
  it("lists the fleet's locations as a tree, root option first", async () => {
    await mount(() => <LocationSelect value="" onChange={() => {}} rootLabel="None" />);
    expect(await treeOptions(trigger())).toEqual(["None", "HQ", "Building 1", "Boardroom"]);
  });

  it("commits the uuid by default and the address a caller asks for", async () => {
    const picked: string[] = [];
    await mount(() => (
      <>
        <LocationSelect value="" onChange={(v) => picked.push(v)} />
        <LocationSelect value="" onChange={(v) => picked.push(v)} addressOf={(l) => l.path || l.name} />
      </>
    ));
    const [a, b] = screen.getAllByRole("button") as HTMLElement[];
    await pickTree(a, "Boardroom");
    await pickTree(b, "Boardroom");
    expect(picked).toEqual([uuidFor("r1"), "hq.b1.board"]);
  });

  it("shows a selection made before the locations land, with its ancestor path", async () => {
    const { qc, server } = await mount(() => <LocationSelect value="hq" onChange={() => {}} addressOf={(l) => l.name} rootLabel="(unplaced)" />, false);
    expect(trigger().textContent).toBe("(unplaced)");
    server.set("/location-types", { location_types: types });
    server.set("/locations", { locations: locs });
    await server.reload(qc);
    await waitFor(() => expect(trigger().textContent).toBe("HQ"));
  });

  it("keeps a location that may not be picked in the tree but refuses it", async () => {
    const [v, setV] = createSignal("");
    await mount(() => <LocationSelect value={v()} onChange={setV} pickable={(l) => l.location_type === "building"} />);
    const options = await openTree(trigger());
    expect(options.map((o) => [o.textContent, o.getAttribute("aria-disabled") === "true"])).toEqual([
      ["HQ", true],
      ["Building 1", false],
      ["Boardroom", true],
    ]);
  });

  it("leaves a location and its subtree out of its own reparent choices", async () => {
    await mount(() => <LocationSelect value="" onChange={() => {}} excludeSubtreeOf={uuidFor("b1")} rootLabel="Root" />);
    expect(await treeOptions(trigger())).toEqual(["Root", "HQ"]);
  });

  it("does not ask for the type catalog when the viewer cannot read it", async () => {
    const placer: Me = { user: { id: "q", kind: "person" }, permissions: ["location:read"], grants: [] };
    const { server } = await mount(() => <LocationSelect value="" onChange={() => {}} rootLabel="None" />, false, placer);
    expect(server.callsTo("GET", "/locations")).toHaveLength(1);
    expect(server.callsTo("GET", "/location-types")).toEqual([]);
  });
});

import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within, cleanup } from "../testing/render";
import Outposts from "./Outposts";
import { type Outpost } from "../lib/outposts";
import { type OutpostEndpoint } from "../lib/outpost_endpoints";
import { idleWatch } from "../testing/idle_watch";
import { type Location } from "../lib/locations";
import { treeValue } from "../components/TreeSelect.testkit";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { toasts } from "../lib/toast";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Table, type Req } from "../testing/server";
import { comeBack } from "../testing/tab";
import { SignedIn } from "../testing/signed_in";
import { revalidated } from "../lib/read";
import { ago, freezeClock } from "../testing/clock";
import { held, shortSaveWait, toastTitles } from "../testing/slow_save";

// The Outposts page is a config over the shared FlatList: a row per collection outpost,
// each labelled by its label (the name/key is the subtitle), a row opening
// the read-edit-save blade (facts, editable identity, the derived Tasks panel, and
// Enroll / Re-enroll in the kebab), and a create Drawer. The fake
// server answers the reads; the enroll / update writes are answered where a
// test drives them.
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const seed: Outpost[] = [
  { name: "edge-hq", label: "HQ Edge Outpost", location: "hq", enrolled: true, description: "HQ closet", last_heartbeat_at: ago(0), release_version: "v0.4.0", tags: { environment: "prod" } }, // up
  { name: "edge-east", label: "East Edge", enrolled: true, last_heartbeat_at: ago(11 * 60_000), release_version: "v9.0.0", release_refusal: "x", server_release: "v0.4.0", tags: {} }, // down (stale), on another release
  { name: "edge-old", enrolled: true, last_heartbeat_at: ago(0), release_version: "v0.1.0", release_refusal: "x", server_release: "v0.4.0", server_release_url: "https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0", tags: {} }, // upgrade required
  { name: "edge-patch", enrolled: true, last_heartbeat_at: ago(0), release_version: "v0.4.1", release_mismatch: true, server_release: "v0.4.0", server_release_url: "https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0", tags: {} }, // up, a patch apart
  { name: "edge-new", enrolled: false, tags: {} }, // never checked in, no label -> labels by key
];
const locSeed: Location[] = [
  { name: "hq", label: "HQ", location_type: "campus" } as Location,
  { name: "east", label: "East", location_type: "campus" } as Location,
];
const endpointSeed: OutpostEndpoint[] = [
  { id: uuidFor("if-hq"), name: "tcp", label: "Display 1 LAN", transport: "tcp", component: "disp-1", component_id: uuidFor("disp-1"), component_label: "Display 1", task_enabled: true, reach: { value: "down", changed_at: ago(120_000) }, last_seen_at: ago(5_000) },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["outpost:read"], grants: [] };

// wire is an outpost as the API sends it: its tags are the effective tags.
const wire = (o: Outpost) => {
  const { tags, ...rest } = o;
  return { ...rest, effective_tags: tags };
};

// lateLocations starts the location directory EMPTY, so a test can deliver it
// after the blade is open and reproduce the order the placement picker actually
// hits: the outpost is in hand well before the directory answers. over adds or
// replaces routes: what a write answers, or the list after it.
async function mount(me: Me, lateLocations = false, over: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "/outposts": { outposts: seed.map(wire) },
    "/locations": { locations: lateLocations ? [] : locSeed },
    "/location-types": { location_types: [] },
    // The blade reads its own outpost's endpoints, live on the outpost's
    // topic; never the fleet's tasks or endpoints (#3579), which no route
    // here answers, so a read of either fails the test.
    "/outposts/{name}/endpoints": (req: Req) => ({ outpost: req.params.name, fresh_for_seconds: 150, endpoints: req.params.name === "edge-hq" ? endpointSeed : [] }),
    "/views:watch": idleWatch,
    // What an outpost's blade reads beside it.
    "/tags": { tags: [] },
    "/outposts/{name}:listTags": { tags: [] },
    "/outposts/{name}/logs": (req: Req) => ({ outpost: req.params.name, logs: [] }),
    ...over,
  });
  const view = render(() => (
    <SignedIn><Outposts /></SignedIn>
  ));
  await server.settle();
  return Object.assign(view, { server });
}

describe("Outposts page", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  // ?n=<name> deep-links to an outpost's blade, the door Platform health's
  // secondary link opens (#1644).
  it("opens the blade a ?n= deep link names", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-hq");
    await mount(owner);
    const blade = await screen.findByRole("dialog");
    expect(within(blade).getByText("HQ closet")).toBeTruthy();
  });

  // Every location above an outpost, one the reader may not open as its name
  // alone (#4029, ADR-3888).
  it("names every location above an outpost, linking only the ones the reader may open", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-hq");
    const above = [{ name: "hq", label: "Headquarters" }, { name: "hq-tower", label: "Tower", id: uuidFor("tower") }, { name: "hq-closet", label: "Closet" }];
    await mount(reader, false, { "/outposts": { outposts: [{ ...wire(seed[0]), location: "hq-closet", above }] } });
    const path = await within(await screen.findByRole("dialog")).findByTestId("outpost-location");
    expect(path.textContent).toBe("Headquarters / Tower / Closet");
    expect(within(path).getAllByRole("link").map((a) => a.textContent)).toEqual(["Tower"]);
  });

  it("labels each row by its label (key as subtitle), falling back to the key, with the status pill", async () => {
    const { getByText, getAllByText } = await mount(owner);
    expect(getByText("HQ Edge Outpost")).toBeTruthy(); // the row's label
    expect(getByText(/edge-hq/)).toBeTruthy(); // key + location in the subtitle
    expect(getByText("East Edge")).toBeTruthy();
    // An outpost with no label falls back to its key, and the shared identity
    // cell suppresses the subtitle when the two are the same string, so the key
    // reads once rather than twice.
    expect(getAllByText("edge-new").length).toBe(1);
    // Status is derived from last_heartbeat_at against the down window.
    expect(getAllByText("up").length).toBe(2);
    expect(getByText("down")).toBeTruthy();
    expect(getByText("never")).toBeTruthy();
    // An outpost the server will not work with wears a red badge.
    expect(getByText("upgrade required").className).toContain("badge-error");
  });

  it("shows each outpost's version: red when it does not work, yellow when only a patch apart", async () => {
    const { getByText } = await mount(owner);
    // A matching version sits in a clear badge, so every version lines up.
    expect(getByText("v0.4.0").className).toContain("bg-transparent");
    expect(getByText("v0.4.0").className).not.toContain("badge-error");
    expect(getByText("v0.1.0").className).toContain("badge-error");
    expect(getByText("v0.4.1").className).toContain("badge-warning");
    window.history.pushState({}, "", "/outposts?n=edge-old");
    await mount(owner);
    const blade = await screen.findByRole("dialog");
    const alert = within(blade).getByRole("alert");
    expect(alert.className).toContain("alert-error");
    expect(alert.textContent).toContain("This outpost runs v0.1.0, which does not work with the server's v0.4.0. The server will not accept its data until they run compatible versions. Until then, the outpost keeps collecting and holds the data.");
    expect(within(alert).getByRole("link", { name: /Download v0\.4\.0/ }).getAttribute("href")).toBe("https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0");
    expect(within(alert).getByRole("link", { name: /How to upgrade/ }).getAttribute("href")).toBe("https://docs.omniglass.hyperscaleav.com/deployment/production/#upgrades-and-rollback");
  });

  it("warns, in yellow, about an outpost a patch apart", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-patch");
    await mount(owner);
    const alert = within(await screen.findByRole("dialog")).getByRole("alert");
    expect(alert.className).toContain("alert-warning");
    expect(alert.textContent).toContain("This outpost runs v0.4.1 and the server runs v0.4.0. They still work together. Put both on the same version when you can.");
    expect(within(alert).getByRole("link", { name: /How to upgrade/ })).toBeTruthy();
  });

  it("offers no download for a server on a development build", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-east");
    await mount(owner);
    const alert = within(await screen.findByRole("dialog")).getByRole("alert");
    expect(within(alert).queryByRole("link", { name: /Download / })).toBeNull();
    expect(within(alert).getByRole("link", { name: /How to upgrade/ })).toBeTruthy();
  });

  it("hides the create affordance without outpost:create, shows it with", async () => {
    const { queryByText } = await mount(reader);
    expect(queryByText("New outpost")).toBeNull();
    // A different person is a fresh page: cleanup also drops the router's kept reads.
    cleanup();
    await mount(owner);
    expect(screen.getByText("New outpost")).toBeTruthy();
  });

  it("gives outpost:update an Edit action that edits label, location, and description", async () => {
    const { server } = await mount(owner, false, { "PATCH /outposts/edge-hq": { name: "edge-hq", label: "HQ Prod", location: "east", enrolled: true } });
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    // Read mode shows the identity; the name (key) is present but not an input.
    expect(await within(blade).findByText("HQ closet")).toBeTruthy();

    fireEvent.click(within(blade).getByLabelText("Edit"));
    // The label input carries the current value; the name is not editable.
    const nameField = within(blade).getByDisplayValue("HQ Edge Outpost");
    fireEvent.input(nameField, { target: { value: "HQ Prod" } });
    fireEvent.click(within(blade).getByText("Save"));

    await waitFor(() => expect(server.callsTo("PATCH", "/outposts/edge-hq")).toHaveLength(1));
  });

  it("shows the outpost's own placement when the location directory answers after edit opened", async () => {
    // The blade opens on the outpost, which is already in the list query; the
    // location directory is a separate query that can answer later. A native
    // <select> kept no value it had no option for, so the picker used to read
    // "(unplaced)" on a placed outpost (#772); the location tree derives its
    // selection from value and options together. Delivered by hand, so the gap
    // is deterministic, never a sleep.
    const { server } = await mount(owner, true);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByLabelText("Edit"));
    await server.settle();
    const picker = () => within(blade).getByLabelText("Location");
    await waitFor(() => expect(treeValue(picker())).toBe("(unplaced)"));

    server.set("/locations", { locations: locSeed });
    await revalidated();
    await server.settle();

    await waitFor(() => expect(treeValue(picker())).toBe("HQ"));
  });

  it("hides Edit and Re-enroll for a reader (no outpost:update / outpost:enroll)", async () => {
    await mount(reader);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Enrolled");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText(/Re-?enroll/i)).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull(); // no outpost:delete
  });

  it("offers a gated Delete that confirms then calls DELETE /outposts/{name}", async () => {
    const confirmSpy = answerConfirms(true);
    const { server } = await mount(owner, false, { "DELETE /outposts/edge-hq": () => reply(null, 204), "/outposts/{name}:previewDelete": { components_losing_history: 0, systems_losing_history: 0 } });
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByText("Delete"));

    await waitFor(() => {
      expect(confirmSpy).toHaveBeenCalled();
      expect(server.callsTo("DELETE", "/outposts/edge-hq")).toHaveLength(1);
    });
  });

  // Its platform component goes with it, and the history kept there about
  // other components (#3820): the dialog says so before it can be confirmed.
  it("warns how many components lose history with the outpost", async () => {
    const { server } = await mount(owner, false, { "/outposts/{name}:previewDelete": { components_losing_history: 4, systems_losing_history: 0 } });
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByText("Delete"));
    const ask = await screen.findByRole("alertdialog");
    expect((await within(ask).findByTestId("delete-warning")).textContent).toContain("4 other components lose history if you delete this.");
    expect(server.callsTo("GET", "/outposts/edge-hq:previewDelete")).toHaveLength(1);
    fireEvent.click(within(ask).getByRole("button", { name: "Cancel" }));
    // The dialog has answered, and whatever the page sent after it has too.
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await server.settle();
    expect(server.callsTo("DELETE", "/outposts/edge-hq")).toHaveLength(0);
  });

  it("shows the outpost's own endpoints on the blade, problems first, without reading the fleet's tasks or endpoints", async () => {
    const { server } = await mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    const attention = await within(blade).findByTestId("needs-attention");
    expect(await within(attention).findByText("Display 1 LAN")).toBeTruthy();
    expect(within(attention).getByText("down 2m ago")).toBeTruthy();
    expect(server.callsTo("GET", "/outposts/edge-hq/endpoints")).toHaveLength(1);
    expect(server.callsTo("GET", "/tasks")).toHaveLength(0);
    expect(server.callsTo("GET", "/endpoints")).toHaveLength(0);
    // The outpost's facts sit above, and the identity fields below.
    expect(within(blade).getByText("Last heartbeat")).toBeTruthy();
    expect(within(blade).getByText("Self-logs")).toBeTruthy();
  });

  it("re-enrolls from the kebab and reveals the token once, copying it and clearing on close", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    await mount(owner, false, { "POST /outposts/{name}:enroll": { name: "edge-hq", token: "og_tok_SECRET" } });
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    // Re-enroll is a secondary action in the kebab, not the primary slot.
    fireEvent.click(await within(blade).findByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Re-enroll"));

    expect(await screen.findByDisplayValue("og_tok_SECRET")).toBeTruthy();
    expect(screen.getByText(/shown once/i)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /copy/i }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("og_tok_SECRET"));

    fireEvent.click(screen.getByText("Done"));
    await waitFor(() => expect(screen.queryByDisplayValue("og_tok_SECRET")).toBeNull());
  });

  it("creates an outpost without enrolling it, then opens its blade with Enroll as the primary action", async () => {
    let created = false;
    const { server } = await mount(owner, false, {
      "POST /outposts/{name}:enroll": { name: "edge-2", token: "og_new_TOKEN" },
      "POST /outposts": () => {
        created = true;
        return reply({ name: "edge-2", enrolled: false, tags: {} }, 201);
      },
      "/outposts": () => ({ outposts: (created ? [...seed, { name: "edge-2", enrolled: false, tags: {} }] : seed).map(wire) }),
    });
    fireEvent.click(screen.getByText("New outpost"));
    const nameInput = (await screen.findByLabelText("Name")) as HTMLInputElement;
    fireEvent.input(nameInput, { target: { value: "edge-2" } });
    // The create form also carries label + location (parity with components).
    expect(screen.getByLabelText("Location")).toBeTruthy();
    // The copy no longer promises a token.
    expect(screen.queryByText(/mints/i)).toBeNull();
    fireEvent.click(screen.getByText("Create outpost"));
    await waitFor(() => expect(screen.queryByLabelText("Name")).toBeNull()); // the create drawer closes

    // The new outpost's blade opens with Enroll as its primary action (not the kebab).
    const blade = await screen.findByRole("dialog");
    expect((await within(blade).findByRole("button", { name: "Enroll" })).closest("ul")).toBeNull();
    expect(toasts().map((t) => t.title)).toContain("Outpost created. Enroll it when the device is ready.");
    // Exactly one write, and none to :enroll; no token is on screen.
    expect(server.calls.filter((c) => c.method !== "GET").map((c) => `${c.method} ${c.path}`)).toEqual(["POST /outposts"]);
    expect(screen.queryByLabelText("Enrollment token")).toBeNull();
  });

  it("enrolls an unenrolled outpost from its primary Enroll button and reveals the token", async () => {
    await mount(owner, false, { "POST /outposts/{name}:enroll": { name: "edge-new", token: "og_first_TOKEN" } });
    fireEvent.click(screen.getByText("edge-new"));
    const blade = await screen.findByRole("dialog");
    const enroll = await within(blade).findByRole("button", { name: "Enroll" });
    expect(enroll.closest("ul")).toBeNull(); // the footer's primary slot, not the kebab menu
    fireEvent.click(enroll);
    expect(await screen.findByDisplayValue("og_first_TOKEN")).toBeTruthy();
  });

  it("keeps Re-enroll in the kebab for an enrolled outpost, with no primary Enroll", async () => {
    await mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Enrolled");
    expect(within(blade).queryByRole("button", { name: "Enroll" })).toBeNull();
  });

  it("lets outpost:create without outpost:enroll create an outpost, and hides Enroll on its blade", async () => {
    const creator: Me = { user: { id: "c", kind: "person" }, permissions: ["outpost:read", "outpost:create"], grants: [] };
    let created = false;
    await mount(creator, false, {
      "POST /outposts": () => {
        created = true;
        return reply({ name: "edge-2", enrolled: false, tags: {} }, 201);
      },
      "/outposts": () => ({ outposts: (created ? [...seed, { name: "edge-2", enrolled: false, tags: {} }] : seed).map(wire) }),
    });
    fireEvent.click(screen.getByText("New outpost"));
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "edge-2" } });
    fireEvent.click(screen.getByText("Create outpost"));
    await waitFor(() => expect(screen.queryByLabelText("Name")).toBeNull());

    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Enrolled");
    expect(within(blade).queryByRole("button", { name: "Enroll" })).toBeNull();
    expect(within(blade).queryByText(/Re-?enroll/i)).toBeNull();
  });

  // The create form's two identity fields are coupled by lib/entities: the operator
  // types the label, the address follows it, and hand-editing the address claims it
  // so a later relabel cannot rewrite what they typed.
  it("derives the outpost name from the label until the name is hand-edited", async () => {
    await mount(owner);
    fireEvent.click(screen.getByText("New outpost"));
    const display = (await screen.findByLabelText("Label")) as HTMLInputElement;
    const name = screen.getByLabelText("Name") as HTMLInputElement;

    fireEvent.input(display, { target: { value: "HQ Closet Outpost" } });
    expect(name.value).toBe("hq-closet-outpost");

    fireEvent.input(name, { target: { value: "edge-hq-1" } });
    fireEvent.input(display, { target: { value: "HQ Closet Outpost 2" } });
    expect(name.value).toBe("edge-hq-1");
  });
});

describe("saving an outpost (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const { server } = await mount(owner, false, { "PATCH /outposts/edge-hq": {} });
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByLabelText("Edit"));
    await server.settle();
    fireEvent.click(within(blade).getByText("Save"));
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });
});

// What is typed into an outpost is the operator's until Save or Cancel (#4192):
// the page reads the outposts again on every tab switch.
describe("an outpost's edit and a tab switch", () => {
  afterEach(() => window.history.pushState({}, "", "/"));

  async function edit() {
    window.history.pushState({}, "", "/outposts?n=edge-hq");
    const patches: unknown[] = [];
    const m = await mount(owner, false, { "PATCH /outposts/{name}": (req: Req) => { patches.push(req.body); return wire(seed[0]); } });
    const blade = await screen.findByRole("dialog");
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const label = () => within(blade).getByPlaceholderText("edge-hq") as HTMLInputElement;
    const save = async () => {
      fireEvent.click(within(blade).getByText("Save"));
      await m.server.settle();
      await waitFor(() => expect(within(blade).queryByText("Save")).toBeNull());
    };
    return { ...m, blade, label, save, patches };
  }
  const now = (o: Partial<Outpost>) => ({ outposts: [wire({ ...seed[0], ...o }), ...seed.slice(1).map(wire)] });

  it("keeps a typed label and saves it", async () => {
    const { server, label, save, patches } = await edit();
    fireEvent.input(label(), { target: { value: "Lobby rack" } });
    await comeBack(server);
    expect(label().value).toBe("Lobby rack");
    await save();
    expect(patches).toEqual([{ label: "Lobby rack" }]);
  });

  it("keeps what was typed and leaves alone what someone else changed", async () => {
    const { server, blade, label, save, patches } = await edit();
    fireEvent.input(label(), { target: { value: "Lobby rack" } });
    server.set("/outposts", now({ location: "east", description: "moved east" }));
    await comeBack(server);
    expect(label().value).toBe("Lobby rack");
    expect((within(blade).getByPlaceholderText("HQ network closet") as HTMLTextAreaElement).value).toBe("moved east");
    await save();
    expect(patches).toEqual([{ label: "Lobby rack" }]);
  });

  it("Cancel drops what was typed", async () => {
    const { server, blade, label, patches } = await edit();
    fireEvent.input(label(), { target: { value: "Lobby rack" } });
    await comeBack(server);
    fireEvent.click(within(blade).getByText("Cancel"));
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(label().value).toBe("HQ Edge Outpost");
    expect(patches).toEqual([]);
  });
});

describe("a New outpost closed before its answer", () => {
  shortSaveWait();

  it("says one thing when it lands", async () => {
    const h = held();
    await mount(owner, false, { "POST /outposts": h.route });
    fireEvent.click(screen.getByText("New outpost"));
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "edge-2" } });
    fireEvent.click(screen.getByText("Create outpost"));
    await screen.findByText(/Still saving/);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    h.answer(reply(wire({ ...seed[0], name: "edge-2" }), 201));
    await waitFor(() => expect(toastTitles()).toContain("Outpost created. Enroll it when the device is ready."));
    await new Promise((r) => setTimeout(r, 30));
    expect(toastTitles()).toHaveLength(1);
  });
});

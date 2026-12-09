import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { Router, Route } from "@solidjs/router";
import Outposts from "./Outposts";
import { OUTPOSTS_KEY, type Outpost } from "../lib/outposts";
import { TASKS_KEY, type Task } from "../lib/tasks";
import { ENDPOINTS_KEY, type Endpoint } from "../lib/endpoints";
import { LOCATIONS_KEY, type Location } from "../lib/locations";
import { LOCATION_TYPES_KEY } from "../lib/location_types";
import { treeValue } from "../components/TreeSelect.testkit";
import { ME_KEY, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { toasts } from "../lib/toast";
import { answerConfirms } from "../lib/confirm.testkit";

// The Outposts page is a config over the shared FlatList: a row per collection outpost,
// each labelled by its label (the name/key is the subtitle), a row opening
// the read-edit-save blade (facts, editable identity, the derived Tasks panel, and
// Enroll / Re-enroll in the kebab), and a create Drawer. Data is seeded into the
// query cache so no server is needed; the enroll / update fetches are faked where a
// test drives them.
const now = Date.now();
const seed: Outpost[] = [
  { name: "edge-hq", label: "HQ Edge Outpost", location: "hq", enrolled: true, description: "HQ closet", last_heartbeat_at: new Date(now).toISOString(), release_version: "v0.4.0", tags: { environment: "prod" } }, // up
  { name: "edge-east", label: "East Edge", enrolled: true, last_heartbeat_at: new Date(now - 11 * 60_000).toISOString(), release_version: "v9.0.0", release_refusal: "x", server_release: "v0.4.0", tags: {} }, // down (stale), on another release
  { name: "edge-old", enrolled: true, last_heartbeat_at: new Date(now).toISOString(), release_version: "v0.1.0", release_refusal: "x", server_release: "v0.4.0", server_release_url: "https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0", tags: {} }, // upgrade required
  { name: "edge-patch", enrolled: true, last_heartbeat_at: new Date(now).toISOString(), release_version: "v0.4.1", release_mismatch: true, server_release: "v0.4.0", server_release_url: "https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0", tags: {} }, // up, a patch apart
  { name: "edge-new", enrolled: false, tags: {} }, // never checked in, no label -> labels by key
];
const locSeed: Location[] = [
  { name: "hq", label: "HQ", location_type: "campus" } as Location,
  { name: "east", label: "East", location_type: "campus" } as Location,
];
const taskSeed: Task[] = [{ id: "t-hq", endpoint_id: uuidFor("if-hq"), mode: "poll", enabled: true, outpost: "edge-hq" }];
const ifaceSeed: Endpoint[] = [{ id: uuidFor("if-hq"), name: "disp-1-tcp", transport: "tcp", component: "disp-1", outpost: "edge-hq" }];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["outpost:read"], grants: [] };

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// lateLocations starts the location directory EMPTY, so a test can deliver it
// after the blade is open and reproduce the order the placement picker actually
// hits: the outpost is in hand well before the directory answers.
function mount(me: Me, lateLocations = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...OUTPOSTS_KEY], seed);
  qc.setQueryData([...LOCATIONS_KEY], lateLocations ? [] : locSeed);
  qc.setQueryData([...LOCATION_TYPES_KEY], []);
  qc.setQueryData([...TASKS_KEY], taskSeed);
  qc.setQueryData([...ENDPOINTS_KEY], ifaceSeed);
  qc.setQueryData([...ME_KEY], me);
  return Object.assign(
    render(() => (
      <QueryClientProvider client={qc}>
        <Router>
          <Route path="*" component={Outposts} />
        </Router>
      </QueryClientProvider>
    )),
    { qc },
  );
}

describe("Outposts page", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    window.history.pushState({}, "", "/");
  });

  // ?n=<name> deep-links to an outpost's blade, the door Platform health's
  // secondary link opens (#1644).
  it("opens the blade a ?n= deep link names", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-hq");
    mount(owner);
    const blade = await screen.findByRole("dialog");
    expect(within(blade).getByText("HQ closet")).toBeTruthy();
  });

  it("labels each row by its label (key as subtitle), falling back to the key, with the status pill", () => {
    const { getByText, getAllByText } = mount(owner);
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
    const { getByText } = mount(owner);
    // A matching version sits in a clear badge, so every version lines up.
    expect(getByText("v0.4.0").className).toContain("bg-transparent");
    expect(getByText("v0.4.0").className).not.toContain("badge-error");
    expect(getByText("v0.1.0").className).toContain("badge-error");
    expect(getByText("v0.4.1").className).toContain("badge-warning");
    window.history.pushState({}, "", "/outposts?n=edge-old");
    mount(owner);
    const blade = await screen.findByRole("dialog");
    const alert = within(blade).getByRole("alert");
    expect(alert.className).toContain("alert-error");
    expect(alert.textContent).toContain("This outpost runs v0.1.0, which does not work with the server's v0.4.0. The server will not accept its data until they run compatible versions. Until then, the outpost keeps collecting and holds the data.");
    expect(within(alert).getByRole("link", { name: /Download v0\.4\.0/ }).getAttribute("href")).toBe("https://github.com/hyperscaleav/omniglass/releases/tag/v0.4.0");
    expect(within(alert).getByRole("link", { name: /How to upgrade/ }).getAttribute("href")).toBe("https://docs.omniglass.hyperscaleav.com/deployment/production/#upgrades-and-rollback");
  });

  it("warns, in yellow, about an outpost a patch apart", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-patch");
    mount(owner);
    const alert = within(await screen.findByRole("dialog")).getByRole("alert");
    expect(alert.className).toContain("alert-warning");
    expect(alert.textContent).toContain("This outpost runs v0.4.1 and the server runs v0.4.0. They still work together. Put both on the same version when you can.");
    expect(within(alert).getByRole("link", { name: /How to upgrade/ })).toBeTruthy();
  });

  it("offers no download for a server on a development build", async () => {
    window.history.pushState({}, "", "/outposts?n=edge-east");
    mount(owner);
    const alert = within(await screen.findByRole("dialog")).getByRole("alert");
    expect(within(alert).queryByRole("link", { name: /Download / })).toBeNull();
    expect(within(alert).getByRole("link", { name: /How to upgrade/ })).toBeTruthy();
  });

  it("hides the create affordance without outpost:create, shows it with", () => {
    const { queryByText, unmount } = mount(reader);
    expect(queryByText("New outpost")).toBeNull();
    unmount();
    mount(owner);
    expect(screen.getByText("New outpost")).toBeTruthy();
  });

  it("gives outpost:update an Edit action that edits label, location, and description", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.includes("/outposts/edge-hq") && method === "PATCH") {
        return json({ name: "edge-hq", label: "HQ Prod", location: "east", enrolled: true });
      }
      return json({ outposts: seed });
    });

    mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    // Read mode shows the identity; the name (key) is present but not an input.
    expect(within(blade).getByText("HQ closet")).toBeTruthy();

    fireEvent.click(within(blade).getByLabelText("Edit"));
    // The label input carries the current value; the name is not editable.
    const nameField = within(blade).getByDisplayValue("HQ Edge Outpost");
    fireEvent.input(nameField, { target: { value: "HQ Prod" } });
    fireEvent.click(within(blade).getByText("Save"));

    await waitFor(() => {
      const patched = vi.mocked(fetch).mock.calls.find(([input]) => (input as Request)?.method === "PATCH");
      expect(patched).toBeTruthy();
    });
  });

  it("shows the outpost's own placement when the location directory answers after edit opened", async () => {
    // The blade opens on the outpost, which is already in the list query; the
    // location directory is a separate query that can answer later. A native
    // <select> kept no value it had no option for, so the picker used to read
    // "(unplaced)" on a placed outpost (#772); the location tree derives its
    // selection from value and options together. Delivered by hand, so the gap
    // is deterministic, never a sleep.
    const { qc } = mount(owner, true);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const picker = () => within(blade).getByLabelText("Location");
    await waitFor(() => expect(treeValue(picker())).toBe("(unplaced)"));

    qc.setQueryData([...LOCATIONS_KEY], locSeed);

    await waitFor(() => expect(treeValue(picker())).toBe("HQ"));
  });

  it("hides Edit and Re-enroll for a reader (no outpost:update / outpost:enroll)", async () => {
    mount(reader);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Enrolled");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText(/Re-?enroll/i)).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull(); // no outpost:delete
  });

  it("offers a gated Delete that confirms then calls DELETE /outposts/{name}", async () => {
    const confirmSpy = answerConfirms(true);
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.includes("/outposts/edge-hq") && method === "DELETE") return new Response(null, { status: 204 });
      return json({ outposts: seed });
    });

    mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(within(blade).getByText("Delete"));

    await waitFor(() => {
      expect(confirmSpy).toHaveBeenCalled();
      const del = vi.mocked(fetch).mock.calls.find(([i]) => (i as Request)?.method === "DELETE");
      expect(del).toBeTruthy();
    });
  });

  it("folds the outpost's derived tasks into a read-only panel on the detail blade", async () => {
    mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Tasks");
    expect(await within(blade).findByText("disp-1-tcp")).toBeTruthy();
    expect(within(blade).getByText("reachability")).toBeTruthy();
    expect(within(blade).queryByText(/soon/i)).toBeNull(); // no "driver fn soon" chip (#2445)
    expect(within(blade).getByText("enabled")).toBeTruthy();
    expect(within(blade).queryByText("poll")).toBeNull(); // the mode mechanism is not shown
  });

  it("re-enrolls from the kebab and reveals the token once, copying it and clearing on close", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.includes(":enroll") && method === "POST") return json({ name: "edge-hq", token: "og_tok_SECRET" });
      return json({ outposts: seed });
    });

    mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    // Re-enroll is a secondary action in the kebab, not the primary slot.
    fireEvent.click(within(blade).getByLabelText("More actions"));
    fireEvent.click(within(blade).getByText("Re-enroll"));

    expect(await screen.findByDisplayValue("og_tok_SECRET")).toBeTruthy();
    expect(screen.getByText(/shown once/i)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /copy/i }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("og_tok_SECRET"));

    fireEvent.click(screen.getByText("Done"));
    await waitFor(() => expect(screen.queryByDisplayValue("og_tok_SECRET")).toBeNull());
  });

  it("creates an outpost without enrolling it, then opens its blade with Enroll as the primary action", async () => {
    const calls: string[] = [];
    let created = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (method !== "GET") calls.push(`${method} ${new URL(url, "http://x").pathname}`);
      if (url.includes(":enroll") && method === "POST") return json({ name: "edge-2", token: "og_new_TOKEN" });
      if (url.endsWith("/outposts") && method === "POST") {
        created = true;
        return json({ name: "edge-2", enrolled: false, tags: {} }, 201);
      }
      return json({ outposts: created ? [...seed, { name: "edge-2", enrolled: false, tags: {} }] : seed });
    });

    mount(owner);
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
    expect(calls).toEqual(["POST /api/v1/outposts"]);
    expect(screen.queryByLabelText("Enrollment token")).toBeNull();
  });

  it("enrolls an unenrolled outpost from its primary Enroll button and reveals the token", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.includes(":enroll") && method === "POST") return json({ name: "edge-new", token: "og_first_TOKEN" });
      return json({ outposts: seed });
    });

    mount(owner);
    fireEvent.click(screen.getByText("edge-new"));
    const blade = await screen.findByRole("dialog");
    const enroll = await within(blade).findByRole("button", { name: "Enroll" });
    expect(enroll.closest("ul")).toBeNull(); // the footer's primary slot, not the kebab menu
    fireEvent.click(enroll);
    expect(await screen.findByDisplayValue("og_first_TOKEN")).toBeTruthy();
  });

  it("keeps Re-enroll in the kebab for an enrolled outpost, with no primary Enroll", async () => {
    mount(owner);
    fireEvent.click(screen.getByText("HQ Edge Outpost"));
    const blade = await screen.findByRole("dialog");
    await within(blade).findByText("Enrolled");
    expect(within(blade).queryByRole("button", { name: "Enroll" })).toBeNull();
  });

  it("lets outpost:create without outpost:enroll create an outpost, and hides Enroll on its blade", async () => {
    const creator: Me = { user: { id: "c", kind: "person" }, permissions: ["outpost:read", "outpost:create"], grants: [] };
    let created = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const url = typeof input === "string" ? input : req.url;
      const method = typeof input === "string" ? "GET" : req.method;
      if (url.endsWith("/outposts") && method === "POST") {
        created = true;
        return json({ name: "edge-2", enrolled: false, tags: {} }, 201);
      }
      return json({ outposts: created ? [...seed, { name: "edge-2", enrolled: false, tags: {} }] : seed });
    });

    mount(creator);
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
    mount(owner);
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

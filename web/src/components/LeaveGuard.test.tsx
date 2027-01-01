import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, beforeEach } from "vitest";
import { onCleanup } from "solid-js";
import { fireEvent, flush, render, renderRoutes, screen, waitFor, within } from "../testing/render";
import { useLocation } from "@solidjs/router";
import AppRoot from "./AppRoot";
import ConfigureFace from "./ConfigureFace";
import FleetRedirect from "../pages/FleetRedirect";
import { ROUTE_MANIFEST } from "../lib/routemanifest";
import { saveWait } from "../lib/leave_guard";
import { BladesContext, createBladeController } from "../lib/blades";
import { createLeaveGuard, type LeaveGuard } from "../lib/leave_guard";
import { resetConfirm } from "../lib/confirm";
import { clearToasts, toasts } from "../lib/toast";
import { uuidFor } from "../lib/testids";
import { SCHEDULE_ROUTES } from "../testing/schedule";
import { reply, serve, type Table } from "../testing/server";

// Leaving a form (#4180, #4181): a link, Back or a reload asks before typed
// text is dropped, nothing asks when nothing was typed, Cancel is off while a
// save is out, and a refusal that lands after the person left is still said.
// Driven through AppRoot, the router's root, as the app mounts it.

const ASK = "Discard your unsaved changes?";
const asked = () => screen.queryByRole("alertdialog", { name: ASK });
const id = uuidFor("lg-sys");
const owner = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

const table: Table = {
  ...SCHEDULE_ROUTES,
  "/auth/me": owner,
  "/auth/status": {},
  "/systems": { systems: [{ id, name: "huddle", label: "Huddle Room", actions: ["update"] }] },
  "/locations": { locations: [] },
  "/location-types": { location_types: [] },
  "/standards": { standards: [] },
  "/system-types": { system_types: [] },
  "/tags": { tags: [] },
  "/components": { components: [] },
  "/systems/{name}:listTags": { tags: [] },
  "/systems/{name}/slots": { slots: [] },
  "/systems/{name}/member-systems": { members: [] },
  "/systems/{name}/health": { health: "healthy", transitions: [] },
  "/systems/{name}/properties": {
    properties: [{ property_type_name: "room-number", label: "Room number", data_type: "string", from_contract: true, is_set: false, required: false }],
  },
  "/views/fleet": { locations: [], systems: [], components: [] },
};

// Every address that only sends the person on.
const REDIRECTS = ROUTE_MANIFEST.filter((r) => r.page === "FleetRedirect").map((r) => r.path);

let at = "";
let guard: LeaveGuard;
function Face() {
  guard = createLeaveGuard();
  const blades = createBladeController();
  const loc = useLocation();
  onCleanup(() => (at = loc.pathname));
  return (
    <BladesContext value={blades}>
      <a href="/elsewhere">Alarms</a>
      {REDIRECTS.map((p) => <a href={p}>{`to ${p}`}</a>)}
      <ConfigureFace kind="system" id={id} guard={guard} />
    </BladesContext>
  );
}
const Elsewhere = () => (
  <div data-testid="elsewhere">
    <a href="/face">Face</a>
  </div>
);

async function mount(over: Table = {}, path = "/face") {
  const server = serve({ ...table, ...over });
  window.history.pushState({}, "", path);
  renderRoutes(
    [
      { path: "/face", component: Face },
      { path: "/elsewhere", component: Elsewhere },
      { path: "/explore", component: () => <div data-testid="explore" /> },
      ...REDIRECTS.map((p) => ({ path: p, component: FleetRedirect })),
    ],
    { root: AppRoot },
  );
  await server.settle();
  return server;
}

const button = (name: string) => screen.getByRole("button", { name });
async function edit() {
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
}
const type = (el: HTMLElement, value: string) => {
  fireEvent.focusIn(el);
  fireEvent.input(el, { target: { value } });
  flush();
};
const typeLabel = () => type(screen.getAllByPlaceholderText("Operator label")[0], "Typed");
// A property's own value: the switch on, then the text.
const typeProperty = async () => {
  const row = await waitFor(() => document.querySelector<HTMLElement>("[data-property=room-number]")!);
  fireEvent.click(within(row).getByRole("checkbox"));
  type(row.querySelector<HTMLInputElement>("input:not([type=checkbox])")!, "4.11");
};
const unload = () => {
  const e = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(e);
  return e.defaultPrevented;
};
const toElsewhere = () => fireEvent.click(screen.getByRole("link", { name: "Alarms" }), { button: 0 });

beforeEach(() => resetConfirm());
afterEach(() => { resetConfirm(); clearToasts(); });

describe("leaving Configure (#4181)", () => {
  for (const [what, typing] of [["a label", async () => typeLabel()], ["only a property value", typeProperty]] as const) {
    it(`asks before a link drops ${what}, and stays on Keep`, async () => {
      await mount();
      await edit();
      await typing();
      toElsewhere();
      await waitFor(() => expect(asked()).toBeTruthy());
      fireEvent.click(within(asked()!).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(asked()).toBeNull());
      expect(screen.queryByTestId("elsewhere")).toBeNull();
      expect(window.location.pathname).toBe("/face");
    });

    it(`asks before a tab switch and before a reload drop ${what}`, async () => {
      await mount();
      await edit();
      await typing();
      expect(guard.confirmLeave()).not.toBe(true);
      expect(unload()).toBe(true);
    });
  }

  it("asks before Back, and goes on Discard", async () => {
    await mount({}, "/elsewhere");
    fireEvent.click(screen.getByRole("link", { name: "Face" }), { button: 0 });
    await edit();
    typeLabel();
    // Edit pushed ?edit=1: the first Back only takes that off, and drops nothing.
    window.history.back();
    await waitFor(() => expect(window.location.search).toBe(""));
    expect(asked()).toBeNull();
    window.history.back();
    await waitFor(() => expect(asked()).toBeTruthy());
    // The router steps forward again while the question is open.
    await waitFor(() => expect(window.location.pathname).toBe("/face"));
    expect(screen.queryByTestId("elsewhere")).toBeNull();
    fireEvent.click(within(asked()!).getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
  });

  it("asks nothing when nothing was typed", async () => {
    await mount();
    await edit();
    expect(unload()).toBe(false);
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
    expect(asked()).toBeNull();
    expect(at).toBeTruthy();
  });

  it("asks nothing once the typing was cancelled", async () => {
    await mount();
    await edit();
    typeLabel();
    fireEvent.click(button("Cancel"));
    flush();
    expect(unload()).toBe(false);
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
  });
});

describe("a Configure save that is out (#4180)", () => {
  const held = () => {
    let answer!: (r: Response) => void;
    const wait = new Promise<Response>((r) => (answer = r));
    return { answer, over: { "PATCH /systems/{name}": () => wait } };
  };

  it("turns Cancel off until the answer is in", async () => {
    const h = held();
    await mount(h.over);
    await edit();
    typeLabel();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    // A reload now would lose the answer, so the browser asks.
    expect(unload()).toBe(true);
    h.answer(reply({ id }, 200));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
  });

  // Nothing typed while a save is out would be in it (#4404).
  for (const [end, status] of [["accepted", 200], ["refused", 500]] as const) {
    it(`holds the form still until the save is ${end}`, async () => {
      const h = held();
      await mount(h.over);
      await edit();
      typeLabel();
      const body = () => screen.getByTestId("configure-body");
      expect(body().hasAttribute("inert")).toBe(false);
      fireEvent.click(button("Save"));
      await waitFor(() => expect(body().hasAttribute("inert")).toBe(true));
      expect(body().contains(screen.getAllByPlaceholderText("Operator label")[0])).toBe(true);
      expect(body().contains(document.querySelector("[data-property=room-number]"))).toBe(true);
      h.answer(reply(status === 200 ? { id } : { status, detail: "no" }, status));
      await waitFor(() => expect(body().hasAttribute("inert")).toBe(false));
    });
  }

  it("lets the person leave, and says a refusal that lands after", async () => {
    const h = held();
    await mount(h.over);
    await edit();
    typeLabel();
    fireEvent.click(button("Save"));
    flush();
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
    h.answer(reply({ status: 500, detail: "boom-from-server" }, 500));
    await waitFor(() => expect(toasts().map((t) => t.title)).toContain("Your change was not saved."));
  });
});

// A redirect is part of the move the person already answered for (#4181).
describe("leaving Configure for an address that redirects", () => {
  const go = (path: string) => fireEvent.click(screen.getByRole("link", { name: `to ${path}` }), { button: 0 });
  const settle = () => new Promise((r) => setTimeout(r, 50));

  it("covers every redirecting route", () => expect(REDIRECTS).toEqual(["/fleet", "/locations", "/systems", "/components"]));

  for (const path of REDIRECTS) {
    it(`asks once for ${path}, and Discard lands on Explore`, async () => {
      await mount();
      await edit();
      typeLabel();
      go(path);
      await waitFor(() => expect(asked()).toBeTruthy());
      fireEvent.click(within(asked()!).getByRole("button", { name: "Discard changes" }));
      await waitFor(() => expect(screen.getByTestId("explore")).toBeTruthy());
      await settle();
      expect(asked()).toBeNull();
      expect(window.location.pathname).toBe("/explore");
    });

    it(`stays on the form when ${path} is called off`, async () => {
      await mount();
      await edit();
      typeLabel();
      go(path);
      await waitFor(() => expect(asked()).toBeTruthy());
      fireEvent.click(within(asked()!).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(asked()).toBeNull());
      expect(screen.getByTestId("configure-face")).toBeTruthy();
      expect(window.location.pathname).toBe("/face");
    });
  }
});

// A save that never answers must not hold the person for good (#4180).
describe("a Configure save the server does not answer", () => {
  const WAITING = /Still saving/;
  beforeEach(() => (saveWait.ms = 40));
  afterEach(() => (saveWait.ms = 10_000));
  const held = () => {
    let answer!: (r: Response) => void;
    const wait = new Promise<Response>((r) => (answer = r));
    return { answer, over: { "PATCH /systems/{name}": () => wait } };
  };
  const saveAndWait = async () => {
    await edit();
    typeLabel();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    expect(screen.queryByText(WAITING)).toBeNull();
    await screen.findByText(WAITING);
  };
  const titles = () => toasts().map((t) => t.title);

  it("says so, lets Cancel out, and tells them it saved", async () => {
    const h = held();
    await mount(h.over);
    await saveAndWait();
    fireEvent.click(button("Cancel"));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
    // Editing again would change what the save still out goes on to send.
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(screen.getByText(WAITING)).toBeTruthy();
    h.answer(reply({ id }, 200));
    await waitFor(() => expect(titles()).toContain("Your save went through."));
    await waitFor(() => expect(screen.queryByText(WAITING)).toBeNull());
    expect(screen.getByRole("button", { name: "Edit" })).toBeTruthy();
  });

  it("tells them a refusal that comes after Cancel", async () => {
    const h = held();
    await mount(h.over);
    await saveAndWait();
    fireEvent.click(button("Cancel"));
    h.answer(reply({ status: 500, detail: "boom-from-server" }, 500));
    await waitFor(() => expect(titles()).toContain("Your change was not saved."));
  });

  it("tells them it saved after they left by a link, with no question", async () => {
    const h = held();
    await mount(h.over);
    await saveAndWait();
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
    expect(asked()).toBeNull();
    h.answer(reply({ id }, 200));
    await waitFor(() => expect(titles()).toContain("Your save went through."));
  });

  it("says a lost answer may have saved, not that it did not", async () => {
    let lose!: (e: Error) => void;
    const wait = new Promise<Response>((_, r) => (lose = r));
    await mount({ "PATCH /systems/{name}": () => wait });
    await saveAndWait();
    fireEvent.click(button("Cancel"));
    lose(new TypeError("Failed to fetch"));
    await waitFor(() => expect(titles().join(" ")).toMatch(/may or may not have been saved/));
    expect(titles()).not.toContain("Your change was not saved.");
  });
});

// Configure sends several requests for one Save: what landed is said (#4180).
describe("a Configure save left before its end", () => {
  afterEach(() => clearToasts());
  const titles = () => toasts().map((t) => t.title);
  const PARTLY = "Part of your change was saved.";

  it("says part was saved when a later request is refused", async () => {
    let answer!: (r: Response) => void;
    const wait = new Promise<Response>((r) => (answer = r));
    await mount({ "POST /systems/{name}:rename": () => ({ id }), "PATCH /systems/{name}": () => wait });
    await edit();
    typeLabel();
    type(document.querySelector<HTMLInputElement>("input.font-data")!, "new-name");
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
    answer(reply({ status: 409, detail: "label taken" }, 409));
    await waitFor(() => expect(titles()).toEqual([PARTLY]));
  });

  it("says part was saved when a property is refused and a field was not", async () => {
    let answer!: (r: Response) => void;
    const wait = new Promise<Response>((r) => (answer = r));
    await mount({ "PATCH /systems/{name}": () => wait, "PUT /systems/{name}/properties/{property}": () => ({}) });
    await edit();
    typeLabel();
    await typeProperty();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
    answer(reply({ status: 409, detail: "label taken" }, 409));
    await waitFor(() => expect(titles()).toEqual([PARTLY]));
  });
});

// A property's failure keeps its own words and its kind: a refusal says the
// server's reason, a lost answer says it may have saved (#4180).
describe("a property save left before its answer", () => {
  afterEach(() => clearToasts());
  const PUT = "PUT /systems/{name}/properties/{property}";

  async function leaveOnePropertySave(route: () => Promise<Response>) {
    await mount({ [PUT]: route });
    await edit();
    await typeProperty();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    toElsewhere();
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeTruthy());
  }
  const said = () => toasts().map((t) => t.title).join(" ");

  it("says a lost answer may have saved", async () => {
    let lose!: (e: Error) => void;
    const wait = new Promise<Response>((_, r) => (lose = r));
    await leaveOnePropertySave(() => wait);
    lose(new TypeError("Failed to fetch"));
    await waitFor(() => expect(said()).toMatch(/may or may not have been saved/));
    expect(said()).not.toContain("Your change was not saved.");
  });

  it("shows the server's own reason for a refusal", async () => {
    let answer!: (r: Response) => void;
    const wait = new Promise<Response>((r) => (answer = r));
    await leaveOnePropertySave(() => wait);
    answer(reply({ status: 422, detail: "room-number is out of range" }, 422));
    await waitFor(() => expect(said()).toContain("Your change was not saved."));
    const body = toasts()[0].body!;
    render(() => <>{body()}</>);
    expect(await screen.findByText("room-number is out of range")).toBeTruthy();
  });
});

describe("a Configure save with more than one thing wrong", () => {
  afterEach(() => clearToasts());

  // The refusal of one property must not hide that another may have saved.
  it("says it may have saved when any property's answer is lost", async () => {
    let lose!: (e: Error) => void;
    const wait = new Promise<Response>((_, r) => (lose = r));
    await mount({
      "PUT /systems/{name}/properties/{property}": () => reply({ status: 422, detail: "out of range" }, 422),
      "PATCH /systems/{name}": () => wait,
    });
    await edit();
    typeLabel();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(button("Cancel")).toBeDisabled());
    lose(new TypeError("Failed to fetch"));
    await waitFor(() => expect(screen.getByText(/may or may not have been saved/)).toBeTruthy());
  });
});

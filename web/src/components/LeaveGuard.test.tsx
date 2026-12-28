import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, beforeEach } from "vitest";
import { onCleanup } from "solid-js";
import { fireEvent, flush, renderRoutes, screen, waitFor, within } from "../testing/render";
import { useLocation } from "@solidjs/router";
import AppRoot from "./AppRoot";
import ConfigureFace from "./ConfigureFace";
import { BladesContext, createBladeController } from "../lib/blades";
import { createLeaveGuard, type LeaveGuard } from "../lib/leave_guard";
import { resetConfirm } from "../lib/confirm";
import { clearToasts, toasts } from "../lib/toast";
import { uuidFor } from "../lib/testids";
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
  "/systems/{name}/health": { health: "healthy", transitions: [] },
  "/systems/{name}/properties": {
    properties: [{ property_type_name: "room-number", label: "Room number", data_type: "string", from_contract: true, is_set: false, required: false }],
  },
  "/views/fleet": { locations: [], systems: [], components: [] },
};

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
  renderRoutes([{ path: "/face", component: Face }, { path: "/elsewhere", component: Elsewhere }], { root: AppRoot });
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

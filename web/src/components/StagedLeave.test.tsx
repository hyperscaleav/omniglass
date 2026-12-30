import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, beforeEach } from "vitest";
import { createSignal, Show } from "solid-js";
import { fireEvent, flush, renderRoutes, screen, waitFor, within } from "../testing/render";
import AppRoot from "./AppRoot";
import BladeStack from "./BladeStack";
import TreeSelect from "./TreeSelect";
import { pickTree } from "./TreeSelect.testkit";
import Users from "../pages/Users";
import Groups from "../pages/Groups";
import Tags from "../pages/Tags";
import { createBladeController, useBladeEdit } from "../lib/blades";
import { useMe } from "../lib/auth";
import { resetConfirm } from "../lib/confirm";
import { uuidFor } from "../lib/testids";
import { serve, type Table } from "../testing/server";

// A change that was picked and not typed is still the person's (#4181): a staged
// grant, member or value, a select, a checkbox, a picker. Escape, Close and a
// link ask before dropping it, and nothing asks when nothing was changed.

const ASK = "Discard your unsaved changes?";
const asked = () => screen.queryByRole("alertdialog", { name: ASK });
const me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const alice = { id: uuidFor("sl-alice"), kind: "person", active: true, person: { username: "alice", label: "Alice Ng" }, grants: [{ id: uuidFor("sl-g1"), role: "admin", scope_kind: "all" }], groups: [] };
const group = { id: uuidFor("sl-hd"), name: "help-desk", label: "Help Desk", member_count: 1, grant_count: 0 };
const tag = { id: uuidFor("sl-tag"), name: "tier", label: "Tier", applies_to: ["component"], propagates: true, allowed_values: ["gold"] };

const table: Table = {
  "/auth/me": me,
  "/auth/status": {},
  "/users": { users: [alice] },
  "/users/{id}": alice,
  "/users/{id}/identity-links": { links: [] },
  "/users/{id}/sessions": { sessions: [] },
  "/user-groups": { groups: [group] },
  "/user-groups/{group}": group,
  "/user-groups/{group}/members": { members: [{ user_id: alice.id, kind: "person", name: "alice" }] },
  "/user-groups/{group}/grants": { grants: [] },
  "/user-groups/{group}/idp-mappings": { mappings: [] },
  "/roles": { roles: [{ id: uuidFor("sl-op"), name: "operator", permissions: [] }], permission_universe: [] },
  "/tags": { tags: [tag] },
  "/locations": { locations: [] },
  "/location-types": { location_types: [] },
  "/systems": { systems: [] },
  "/components": { components: [] },
};

async function mount(Page: () => ReturnType<typeof Groups>) {
  const server = serve(table);
  window.history.pushState({}, "", "/here");
  function Here() {
    const who = useMe();
    return (
      <Show when={who.data}>
        <a href="/elsewhere">Alarms</a>
        <Page />
      </Show>
    );
  }
  renderRoutes([{ path: "/here", component: Here }, { path: "/elsewhere", component: () => <div data-testid="elsewhere" /> }], { root: AppRoot });
  await server.settle();
  return server;
}

const aside = () => document.querySelector<HTMLElement>("aside[data-blade]");
async function open(Page: () => ReturnType<typeof Groups>, row: string) {
  const server = await mount(Page);
  fireEvent.click(await screen.findByText(row));
  await server.settle();
  fireEvent.click(within(aside()!).getByRole("button", { name: "Edit" }));
  await server.settle();
  return server;
}

const ways: [string, () => void][] = [
  ["Escape", () => fireEvent.keyDown(window, { key: "Escape" })],
  ["Close", () => fireEvent.click(within(aside()!).getByRole("button", { name: "Close" }))],
  ["a link", () => fireEvent.click(screen.getByRole("link", { name: "Alarms", hidden: true }), { button: 0 })],
];

const cases: [string, () => ReturnType<typeof Groups>, string, () => void][] = [
  ["a user with a grant marked for removal", Users, "Alice Ng", () => fireEvent.click(within(aside()!).getByLabelText("Remove admin @ all"))],
  [
    "a user with a staged grant",
    Users,
    "Alice Ng",
    () => {
      const box = within(aside()!).getByRole("combobox", { name: "Add a grant" });
      fireEvent.focus(box);
      flush();
      // Picked with the pointer: nothing is typed.
      for (const name of [/operator/, /all/i]) {
        fireEvent.mouseDown(within(aside()!).getAllByRole("option", { name })[0]);
        flush();
      }
    },
  ],
  ["a group with a member marked for removal", Groups, "Help Desk", () => fireEvent.click(within(aside()!).getAllByLabelText("Remove")[0])],
  ["a tag with a value removed", Tags, "Tier", () => fireEvent.click(within(aside()!).getByLabelText("Remove gold"))],
  ["a tag with a box ticked", Tags, "Tier", () => {
    const box = within(aside()!).getAllByRole("checkbox")[1];
    fireEvent.pointerDown(box);
    fireEvent.click(box);
  }],
];

beforeEach(() => resetConfirm());
afterEach(() => { resetConfirm(); window.history.pushState({}, "", "/"); });

describe("leaving a panel with a change that was not typed (#4181)", () => {
  for (const [what, Page, row, change] of cases) {
    for (const [how, leave] of ways) {
      it(`asks before ${how} drops ${what}`, async () => {
        await open(Page, row);
        change();
        flush();
        leave();
        await waitFor(() => expect(asked()).toBeTruthy());
        expect(aside()).toBeTruthy();
        expect(screen.queryByTestId("elsewhere")).toBeNull();
      });
    }
  }

  for (const [what, Page, row] of [["a user", Users, "Alice Ng"], ["a group", Groups, "Help Desk"], ["a tag", Tags, "Tier"]] as const) {
    for (const [how, leave] of ways) {
      it(`does not ask on ${how} from ${what} with nothing changed`, async () => {
        await open(Page, row);
        leave();
        await waitFor(() => expect(how === "a link" ? screen.queryByTestId("elsewhere") : !aside() || null).toBeTruthy());
        expect(asked()).toBeNull();
      });
    }
  }
});

describe("a picked value in an edit panel (#4181)", () => {
  function panel() {
    const ctl = createBladeController();
    const Body = () => {
      const edit = useBladeEdit();
      const [at, setAt] = createSignal("a");
      edit.bind({ save: async () => {} });
      return (
        <Show when={edit.editing()} fallback={<p>read</p>}>
          <TreeSelect items={[{ id: "a", value: "a", label: "Alpha", rank: 0 }, { id: "b", value: "b", label: "Beta", rank: 0 }]} value={at()} onChange={setAt} />
          <select aria-label="Kind"><option value="x">x</option><option value="y">y</option></select>
        </Show>
      );
    };
    renderRoutes([{ path: "/", component: () => <BladeStack controller={ctl} registry={{ thing: { Title: () => <>T</>, Body } }} /> }]);
    ctl.push({ kind: "thing", id: "1" });
    flush();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    flush();
  }
  const escape = () => { fireEvent.keyDown(window, { key: "Escape" }); flush(); };
  const select = (value: string) => {
    const el = screen.getByLabelText("Kind");
    fireEvent.focusIn(el);
    fireEvent.change(el, { target: { value } });
    flush();
  };

  it("asks after a select", async () => {
    panel();
    select("y");
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
  });
  it("asks after a tree picker", async () => {
    panel();
    const trigger = within(aside()!).getByRole("button", { name: /Alpha/ });
    fireEvent.focusIn(trigger);
    await pickTree(trigger, "Beta");
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
  });
  it("does not ask when the choice is put back", () => {
    panel();
    select("y");
    select("x");
    escape();
    expect(asked()).toBeNull();
    expect(aside()).toBeNull();
  });
});

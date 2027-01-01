import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, flush } from "../testing/render";
import { SERVER_PIN } from "../lib/outposts";
import ConfigureFace, { type ConfigureKind } from "./ConfigureFace";
import { BladesContext, createBladeController } from "../lib/blades";
import { anyUnsaved } from "../lib/leave_guard";
import type { Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// A page opened from an edit link (?edit=1) with nothing typed is left without
// a question (#4377), however late each list arrives.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const sys = uuidFor("el-sys");
const other = uuidFor("el-other");
const hq = uuidFor("el-hq");
const room = uuidFor("el-room");
const comp = uuidFor("el-comp");
const actions = ["create", "update", "delete"];
const member = (system_id: string, primary: boolean) => ({ component: "mic", component_id: comp, component_health: "healthy", primary, system: system_id, system_id, system_count: 2 });

const SEVERITIES = [
  { id: uuidFor("el-sev-i"), name: "info", label: "Info", rank: 1, color: "info", health_effect: "none" },
  { id: uuidFor("el-sev-w"), name: "warning", label: "Warning", rank: 2, color: "warning", health_effect: "degraded" },
];
const routes: Table = {
  "/auth/me": owner,
  "/components": { components: [{ id: comp, name: "mic", label: "Mic", product: "generic-device", location_id: room, system_id: sys, actions }] },
  "/systems": { systems: [{ id: sys, name: "huddle", label: "Huddle", standard: "std", system_type: "huddle", location_id: room, actions }, { id: other, name: "board", label: "Board", actions }] },
  "/locations": {
    locations: [
      { id: hq, name: "hq", label: "Headquarters", location_type: "campus", parent_id: null, actions },
      { id: room, name: "room", label: "Room 1", location_type: "room", parent_id: hq, actions },
    ],
  },
  "/components/{name}/memberships": { memberships: [member(sys, true), member(other, false)] },
  "/products": { products: [{ id: uuidFor("el-prod"), name: "generic-device", label: "Generic Device" }] },
  "/standards": { standards: [{ id: uuidFor("el-std"), name: "std", label: "Standard" }] },
  "/system-types": { system_types: [{ id: uuidFor("el-st"), name: "huddle", label: "Huddle" }] },
  "/location-types": { location_types: [{ id: uuidFor("el-t1"), name: "campus", label: "Campus" }, { id: uuidFor("el-t2"), name: "room", label: "Room" }] },
  "/endpoints": { endpoints: [] },
  "/outposts": { outposts: [] },
  ...SCHEDULE_ROUTES,
  "/severity-levels": { severity_levels: [] },
  "/tags": { tags: [] },
  "/components/{name}:listTags": { tags: [] },
  "/systems/{name}:listTags": { tags: [] },
  "/locations/{name}:listTags": { tags: [] },
  "/components/{name}/alarms": { alarms: [] },
  "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
  "/locations/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
  "/components/{name}/effective-secrets": { secrets: [] },
  "/components/{name}/effective-tags": { tags: [] },
  "/components/{name}/effective-variables": { variables: [] },
  "/components/{name}/properties": { properties: [] },
  "/systems/{name}/properties": { properties: [] },
  "/locations/{name}/properties": { properties: [] },
  "/components/{name}/reachability": { component: "mic", endpoints: [] },
  "/systems/{name}/health": { health: "healthy", transitions: [] },
  "/systems/{name}/slots": { slots: [] },
  "/systems/{name}/member-systems": { members: [] },
};

const id: Record<ConfigureKind, string> = { component: comp, system: sys, location: room };

// Mounts the face from its edit link, holding one list's answer back.
function open(kind: ConfigureKind, held?: string, url = "/x?edit=1") {
  let release = () => {};
  const gate = new Promise<void>((r) => (release = r));
  const server = serve(held ? { ...routes, [held]: async () => (await gate, routes[held]) } : routes);
  window.history.pushState({}, "", url);
  render(() => (
    <BladesContext value={createBladeController()}>
      <SignedIn><ConfigureFace kind={kind} id={id[kind]} /></SignedIn>
    </BladesContext>
  ));
  return { server, release };
}

const editing = () => waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeTruthy());
// Focus passing over every control is not a change to any of them.
const passOver = () => {
  for (const el of document.querySelectorAll<HTMLElement>("select, input, [role=combobox], [data-field-target]")) fireEvent.focusIn(el);
};

// Every other request has been sent and answered: the calls have stopped
// growing. Those answers are immediate, unlike the held one.
const restAnswered = async (server: ReturnType<typeof serve>) => {
  for (let quiet = 0, seen = -1; quiet < 5; ) {
    await new Promise((r) => setTimeout(r, 0));
    flush();
    quiet = server.calls.length === seen && seen > 0 ? quiet + 1 : 0;
    seen = server.calls.length;
  }
};

const lists: Record<ConfigureKind, string[]> = {
  component: ["/components", "/systems", "/locations", "/components/{name}/memberships", "/products"],
  system: ["/systems", "/locations", "/standards", "/system-types"],
  location: ["/locations", "/location-types"],
};

describe("a page opened from an edit link (#4377)", () => {
  for (const kind of Object.keys(lists) as ConfigureKind[]) {
    for (const list of lists[kind]) {
      it(`${kind}: ${list} arrives late, and leaving asks nothing`, async () => {
        const { server, release } = open(kind, list);
        // The form opens without any list but its own, so wait for it: the held
        // one must arrive after. Without its own, wait for all the others.
        if (list === lists[kind][0]) await restAnswered(server);
        else await editing();
        expect(anyUnsaved()).toBe(false);
        passOver();
        release();
        await server.settle();
        await editing();
        expect(anyUnsaved()).toBe(false);
      });
    }

    it(`${kind}: a typed change still asks, and typing it back does not`, async () => {
      const { server } = open(kind);
      await editing();
      await server.settle();
      const label = screen.getByLabelText("Label") as HTMLInputElement;
      const was = label.value;
      fireEvent.focusIn(label);
      fireEvent.click(label);
      fireEvent.input(label, { target: { value: "Something else" } });
      expect(anyUnsaved()).toBe(true);
      fireEvent.input(label, { target: { value: was } });
      expect(anyUnsaved()).toBe(false);
    });
  }

  // These two lists fill menus in panels beside the form. Tabbing onto the menu
  // before they answer, then changing nothing, is no change.
  for (const [kind, list, menu] of [
    ["location", "/outposts", "Outpost"],
    ["location", "/schedules", "Service hours"],
    ["system", "/schedules", "Service hours"],
  ] as const) {
    it(`${kind}: ${menu} passed over while its list loads asks nothing`, async () => {
      // Each already has one assigned here, so its menu takes a value once the
      // list fills it.
      const mine = { owner_kind: kind, owner_id: id[kind], owner_name: "it", winner: true };
      const assigned = {
        ...routes,
        "/locations/{name}/effective-placement": { placement: { source: "assigned", outpost: "edge-a", from: { kind: "location", id: room, name: "room" } }, candidates: [{ ...mine, outpost: "edge-a" }] },
        [`/${kind}s/{name}/effective-service-hours`]: { schedule: { id: uuidFor("el-sc"), name: "work-hours", label: "Work hours" }, source: { kind }, assigned_here: true, candidates: [{ ...mine, schedule: { id: uuidFor("el-sc"), name: "work-hours", label: "Work hours" } }] },
      };
      const answers: Table = {
        "/outposts": { outposts: [{ id: uuidFor("el-op"), name: "edge-a", label: "Edge A" }] },
        "/schedules": { schedules: [{ id: uuidFor("el-sc"), name: "work-hours", label: "Work hours" }] },
      };
      let release = () => {};
      const gate = new Promise<void>((r) => (release = r));
      const server = serve({ ...assigned, ...answers, [list]: async () => (await gate, answers[list]) });
      window.history.pushState({}, "", "/x?edit=1");
      render(() => (
        <BladesContext value={createBladeController()}>
          <SignedIn><ConfigureFace kind={kind} id={id[kind]} /></SignedIn>
        </BladesContext>
      ));
      await editing();
      const select = await screen.findByRole("combobox", { name: menu });
      fireEvent.focusIn(select);
      release();
      await server.settle();
      expect(anyUnsaved()).toBe(false);
    });
  }

  // A pick not yet applied is a change, and picking it back is not.
  for (const [kind, menu, value] of [
    ["location", "Outpost", "edge-a"],
    ["location", "Service hours", "work-hours"],
    ["system", "Service hours", "work-hours"],
    ["component", "Outpost", "edge-a"],
    ["component", "Alarm severity", "warning"],
  ] as const) {
    it(`${kind}: a picked ${menu} still asks`, async () => {
      const server = serve({
        ...routes,
        "/outposts": { outposts: [{ id: uuidFor("el-op"), name: "edge-a", label: "Edge A" }] },
        "/schedules": { schedules: [{ id: uuidFor("el-sc"), name: "work-hours", label: "Work hours" }] },
        "/severity-levels": { severity_levels: SEVERITIES },
      });
      window.history.pushState({}, "", "/x?edit=1");
      render(() => (
        <BladesContext value={createBladeController()}>
          <SignedIn><ConfigureFace kind={kind} id={id[kind]} /></SignedIn>
        </BladesContext>
      ));
      await editing();
      await server.settle();
      const select = (await screen.findByRole("combobox", { name: menu })) as HTMLSelectElement;
      const was = select.value;
      fireEvent.focusIn(select);
      fireEvent.change(select, { target: { value } });
      expect(anyUnsaved()).toBe(true);
      fireEvent.change(select, { target: { value: was } });
      expect(anyUnsaved()).toBe(false);
    });
  }

  // Every other menu the page draws, with each of its lists held back in turn.
  for (const kind of Object.keys(lists) as ConfigureKind[]) {
    for (const list of ["/severity-levels", "/outposts", "/schedules", "/tags", "/endpoints"]) {
      it(`${kind}: every menu passed over while ${list} loads asks nothing`, async () => {
        const full: Table = { ...routes, "/severity-levels": { severity_levels: SEVERITIES } };
        let release = () => {};
        const gate = new Promise<void>((r) => (release = r));
        const server = serve({ ...full, [list]: async () => (await gate, full[list]) });
        window.history.pushState({}, "", "/x?edit=1");
        render(() => (
          <BladesContext value={createBladeController()}>
            <SignedIn><ConfigureFace kind={kind} id={id[kind]} /></SignedIn>
          </BladesContext>
        ));
        await editing();
        await restAnswered(server);
        passOver();
        release();
        await server.settle();
        expect(anyUnsaved()).toBe(false);
      });
    }
  }

  it("component: a pick asks for a person who may not list outposts", async () => {
    const rights = ["component:>", "system:>", "location:>"];
    const limited: Me = { ...owner, permissions: rights, fleet_permissions: rights };
    const server = serve({ ...routes, "/auth/me": limited });
    window.history.pushState({}, "", "/x?edit=1");
    render(() => (
      <BladesContext value={createBladeController()}>
        <SignedIn><ConfigureFace kind="component" id={comp} /></SignedIn>
      </BladesContext>
    ));
    await editing();
    await restAnswered(server);
    const pick = screen.getByRole("combobox", { name: "Outpost" }) as HTMLSelectElement;
    fireEvent.focusIn(pick);
    fireEvent.change(pick, { target: { value: SERVER_PIN } });
    flush();
    expect(anyUnsaved()).toBe(true);
    expect(server.calls.some((c) => c.path === "/outposts")).toBe(false);
  });

  // A read that failed is over, not loading: the menu counts again.
  for (const [kind, label, failed, value] of [
    ["component", "Outpost", "/outposts", SERVER_PIN],
    ["component", "Outpost", "/components/{name}/effective-placement", SERVER_PIN],
    ["location", "Service hours", "/locations/{name}/effective-service-hours", "work-hours"],
    ["system", "Service hours", "/systems/{name}/effective-service-hours", "work-hours"],
  ] as const) {
    it(`${kind}: a pick in ${label} still asks after ${failed} failed`, async () => {
      const server = serve({
        ...routes,
        "/schedules": { schedules: [{ id: uuidFor("el-sc"), name: "work-hours", label: "Work hours" }] },
        [failed]: () => reply({ detail: "Not now." }, 500),
      });
      window.history.pushState({}, "", "/x?edit=1");
      render(() => (
        <BladesContext value={createBladeController()}>
          <SignedIn><ConfigureFace kind={kind} id={id[kind]} /></SignedIn>
        </BladesContext>
      ));
      await editing();
      await restAnswered(server);
      expect(server.calls.some((c) => c.path.endsWith(failed.split("/").pop()!))).toBe(true);
      const pick = screen.getByRole("combobox", { name: label }) as HTMLSelectElement;
      fireEvent.focusIn(pick);
      fireEvent.change(pick, { target: { value } });
      flush();
      expect(anyUnsaved()).toBe(true);
    });
  }

  it("component: a removed system still asks", async () => {
    const { server } = open("component");
    await editing();
    await server.settle();
    expect(anyUnsaved()).toBe(false);
    fireEvent.click(await screen.findByRole("button", { name: "Remove Board" }));
    expect(anyUnsaved()).toBe(true);
  });

  it("system: a picked standard still asks", async () => {
    const { server } = open("system");
    await editing();
    await server.settle();
    const select = screen.getByRole("combobox", { name: /standard/i });
    fireEvent.focusIn(select);
    fireEvent.change(select, { target: { value: "" } });
    expect(anyUnsaved()).toBe(true);
  });
});

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, flush, render, screen, waitFor, within } from "../testing/render";
import { Show } from "solid-js";
import EntityForm from "./EntityForm";
import Groups from "../pages/Groups";
import { pickInPicker } from "./ui/Picker.testkit";
import { BladesContext, createBladeController, createEditSlot, type BladeEdit } from "../lib/blades";
import { useMe, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req, type Server } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// The rule after a lost answer (lib/changes), as a table (#4184). One Save is
// lost, then: the request was stored or never arrived, the page read again or
// not, the person changed nothing, took it back or picked something else, and
// someone else changed the same thing or did not. A second Save must leave what
// the person asks for, send only the steps to it, and close.

afterEach(() => {
  cleanup();
  window.history.pushState({}, "", "/");
});

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

type Cell = { arrived: boolean; reread: boolean; action: Action; other: boolean };
// "and back": taken back, then asked for again.
type Action = "nothing" | "take back" | "pick other" | "and back";
const cells: Cell[] = [true, false].flatMap((arrived) =>
  [true, false].flatMap((reread) =>
    (["nothing", "take back", "pick other", "and back"] as const).flatMap((action) =>
      [false, true].map((other) => ({ arrived, reread, action, other })))));
const called = (c: Cell) =>
  `${c.arrived ? "stored" : "never arrived"}, ${c.reread ? "page read again" : "page not read"}, ${c.action}, ${c.other ? "someone else changed it" : "nobody else"}`;

// The network: the next write is lost, stored or not, and reads fail while down.
function network(cell: Cell) {
  // skip: how many writes get through before the one that is lost.
  // allow: how many writes get through before the refusals start.
  const net = { down: false, armed: false, skip: 0, refuse: false, allow: 0, blind: false };
  const lost = (): never => {
    throw new TypeError("network error");
  };
  return {
    net,
    read: <T,>(body: () => T) => () => (net.down ? lost() : body()),
    write: (apply: (req: Req) => unknown) => (req: Req) => {
      if (net.down) lost();
      if (net.refuse && net.allow-- <= 0) {
        // Blind: the reads after the refusal fail too.
        net.down = net.blind;
        return reply({ detail: "Not allowed." }, 403);
      }
      if (!net.armed || net.skip-- > 0) return apply(req) ?? reply(null, 204);
      net.armed = false;
      net.down = !cell.reread;
      if (cell.arrived) apply(req);
      return lost();
    },
  };
}

type Thing = {
  // Opens the form, with what is stored before the person does anything.
  open(cell: Cell): Promise<Run>;
  // What must be stored at the end.
  want(cell: Cell): unknown;
  // Where one stored value is not one write.
  steps?(from: unknown, to: unknown): number;
};
type Run = {
  server: Server;
  net: { down: boolean; armed: boolean; skip: number; refuse: boolean; allow: number; blind: boolean };
  ask(): void | Promise<void>;
  takeBack(): void | Promise<void>;
  pickOther(): void | Promise<void>;
  someoneElse(): void;
  stored(): unknown;
  save(): Promise<void>;
  closed(): boolean;
};

async function act(r: Run, action: Action) {
  if (action === "take back") await r.takeBack();
  if (action === "pick other") await r.pickOther();
  if (action === "and back") {
    await r.takeBack();
    flush();
    await r.ask();
  }
}

// How many writes separate two stored states: one per item added or removed,
// one for a value that differs.
const steps = (from: unknown, to: unknown) =>
  Array.isArray(from) && Array.isArray(to)
    ? from.filter((x) => !to.includes(x)).length + to.filter((x) => !from.includes(x)).length
    : from === to ? 0 : 1;

// ---- a component's face: its label, its systems ----------------------------

const comp = uuidFor("mf-comp");
const [alpha, beta, gamma, delta] = ["mf-sys-a", "mf-sys-b", "mf-sys-g", "mf-sys-d"].map(uuidFor);
const rooms = new Map([[alpha, "Alpha Room"], [beta, "Beta Room"], [gamma, "Gamma Room"], [delta, "Delta Room"]]);

type Held = { id: string; primary: boolean };

async function face(cell: Cell, first: Held[]) {
  const n = network(cell);
  const state = { label: "Before", held: first };
  const rows = () => state.held.map((h) => ({ component: "mic", component_id: comp, component_health: "healthy", system: h.id, system_id: h.id, primary: h.primary, system_count: state.held.length }));
  const row = () => ({ id: comp, name: "mic", label: state.label, product: "generic-device", system_count: state.held.length, actions: ["create", "update", "delete"] });
  const has = (id: string) => state.held.some((h) => h.id === id);
  const server = serve({
    "/auth/me": me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/components": n.read(() => ({ components: [row()] })),
    "PATCH /components/{name}": n.write((req) => {
      state.label = (req.body as { label: string }).label;
      return row();
    }),
    "/components/{name}/memberships": n.read(() => ({ memberships: rows() })),
    "PUT /systems/{name}/members/{component}": n.write((req) => {
      if (!has(req.params.name)) state.held = [...state.held, { id: req.params.name, primary: false }];
    }),
    "POST /systems/{name}/members/{component}:setPrimary": n.write((req) => {
      state.held = state.held.map((h) => ({ ...h, primary: h.id === req.params.name }));
    }),
    "DELETE /systems/{name}/members/{component}": n.write((req) => {
      state.held = state.held.filter((h) => h.id !== req.params.name);
    }),
    "/systems": { systems: [...rooms].map(([id, label]) => ({ id, name: label, label, actions: ["update"] })) },
    "/systems/{name}/slots": { slots: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/products": { products: [] },
    "/tags": { tags: [] },
    "/endpoints": { endpoints: [] },
    "/outposts": { outposts: [] },
    ...SCHEDULE_ROUTES,
    "/severity-levels": { severity_levels: [] },
    "/components/{name}:listTags": { tags: [] },
    "/components/{name}/alarms": { alarms: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/components/{name}/effective-secrets": { secrets: [] },
    "/components/{name}/effective-tags": { tags: [] },
    "/components/{name}/effective-variables": { variables: [] },
    "/components/{name}/properties": { properties: [] },
    "/components/{name}/reachability": { component: "mic", endpoints: [] },
  });
  window.history.pushState({}, "", "/x");
  let slot!: BladeEdit;
  render(() => {
    slot = createEditSlot();
    return <BladesContext value={createBladeController()}><SignedIn><EntityForm kind="component" id={comp} slot={slot} host="blade" /></SignedIn></BladesContext>;
  });
  await server.settle();
  slot.begin();
  flush();
  const form = await screen.findByTestId("entity-form");
  const also = async (id: string) => pickInPicker(await within(form).findByRole("combobox", { name: "Also serves..." }), rooms.get(id)!);
  return {
    state,
    form,
    also,
    drop: (id: string) => {
      fireEvent.click(within(form).getByRole("button", { name: `Remove ${rooms.get(id)}` }));
    },
    // Another person toggles a membership.
    toggle: (id: string) => {
      state.held = has(id) ? state.held.filter((h) => h.id !== id) : [...state.held, { id, primary: false }];
    },
    ids: () => state.held.map((h) => h.id).sort(),
    run: {
      server,
      net: n.net,
      save: async () => {
        await slot.save().catch(() => {});
        await server.settle();
      },
      closed: () => !slot.editing(),
    },
  };
}

// ---- a user group's blade: its grants, members and provider groups ---------

const G = uuidFor("g-hd");
const roles = ["viewer", "operator"].map((r) => ({ id: uuidFor(`r-${r}`), name: r, label: r, permissions: [] }));
const people = ["ann", "bob"].map((u) => ({ id: uuidFor(`u-${u}`), kind: "person", active: true, person: { username: u }, grants: [], groups: [] }));

function Page() {
  const who = useMe();
  return <Show when={who.data}><Groups /></Show>;
}

// A group holding `first` in one of its three lists.
async function group(cell: Cell, list: "grants" | "members" | "mappings", first: string[]) {
  const n = network(cell);
  let next = 0;
  // A name (a role, a user, a claim value) with the id the server gave it.
  const state = { rows: first.map((name) => ({ name, id: uuidFor(`row-${next++}`) })) };
  const of = (l: string) => (l === list ? state.rows : []);
  const put = (name: string) => {
    if (!state.rows.some((r) => r.name === name)) state.rows = [...state.rows, { name, id: uuidFor(`row-${next++}`) }];
  };
  const cut = (match: (r: { name: string; id: string }) => boolean) => {
    state.rows = state.rows.filter((r) => !match(r));
  };
  const userName = (id: string) => people.find((p) => p.id === id)!.person.username;
  const summary = { id: G, name: "help-desk", label: "Help Desk", member_count: 0, grant_count: 0 };
  const server = serve({
    "/auth/me": me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/user-groups": n.read(() => ({ groups: [summary] })),
    "/user-groups/{group}": n.read(() => summary),
    "/user-groups/{group}/members": n.read(() => ({ members: of("members").map((r) => ({ user_id: people.find((p) => p.person.username === r.name)!.id, name: r.name, kind: "person", source: "manual" })) })),
    "POST /user-groups/{group}/members": n.write((req) => put(userName((req.body as { user_id: string }).user_id))),
    "DELETE /user-groups/{group}/members/{user}": n.write((req) => cut((r) => r.name === userName(req.params.user))),
    "/user-groups/{group}/idp-mappings": n.read(() => ({ mappings: of("mappings").map((r) => ({ id: r.id, claim_value: r.name, issuer: "https://idp.example.com" })) })),
    "POST /user-groups/{group}/idp-mappings": n.write((req) => {
      put((req.body as { claim_value: string }).claim_value);
      return reply({}, 201);
    }),
    "DELETE /user-groups/{group}/idp-mappings/{mapping}": n.write((req) => cut((r) => r.id === req.params.mapping)),
    "/user-groups/{group}/grants": n.read(() => ({ grants: of("grants").map((r) => ({ id: r.id, role: r.name, scope_kind: "all" })) })),
    "POST /user-groups/{group}/grants": n.write((req) => {
      put(roles.find((r) => r.id === (req.body as { role: string }).role)!.name);
      return reply({}, 201);
    }),
    "DELETE /user-groups/{group}/grants/{grant}": n.write((req) => cut((r) => r.id === req.params.grant)),
    "/users": { users: people },
    "/roles": { roles, permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  });
  window.history.pushState({}, "", `/?open=${G}&edit=1`);
  render(() => <Page />);
  await server.settle();
  await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
  const blade = () => document.querySelector<HTMLElement>("aside[data-blade]")!;
  return {
    state,
    blade,
    names: () => state.rows.map((r) => r.name).sort(),
    toggle: (name: string) => (state.rows.some((r) => r.name === name) ? cut((r) => r.name === name) : put(name)),
    run: {
      server,
      net: n.net,
      save: async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save" }));
        await server.settle();
      },
      closed: () => screen.queryByRole("button", { name: "Save" }) === null,
    },
  };
}

// ---- the things ------------------------------------------------------------

// A list item the person adds: x, or y instead.
const adding = <T,>(x: T, y: T) => (c: Cell) => (c.action === "take back" ? [] : c.action === "pick other" ? [y] : [x]);
// A list item the person removes from [x, y]: x, or y instead.
const removing = <T,>(x: T, y: T) => (c: Cell) => (c.action === "take back" ? [x, y].sort() : c.action === "pick other" ? [x] : [y]);
// One value: O as opened, M as asked, N picked after, T someone else's.
const single = <T,>(O: T, M: T, N: T, T_: T) => (c: Cell) => {
  if (c.action === "pick other") return N;
  if (c.other) return T_;
  return c.action === "take back" ? O : M;
};

const staged = (name: string) => screen.queryByRole("button", { name: new RegExp(`^Remove (staged )?${name} @ all$`) });
function stageGrant(role: string) {
  const restore = screen.queryByRole("button", { name: `Restore ${role} @ all` });
  if (restore) return void fireEvent.click(restore);
  const box = screen.getByRole("combobox", { name: "Add a grant" });
  for (const v of [role, "all"]) {
    fireEvent.input(box, { target: { value: v } });
    fireEvent.keyDown(box, { key: "Enter" });
  }
}
const unstageGrant = (role: string) => {
  fireEvent.click(staged(role)!);
  flush();
};
function addMember(blade: HTMLElement, name: string) {
  const select = [...blade.querySelectorAll("select")].find((s) => s.options[0]?.textContent === "Add a member...")!;
  fireEvent.change(select, { target: { value: people.find((p) => p.person.username === name)!.id } });
  flush();
  fireEvent.click(within(select.parentElement!).getByRole("button", { name: "Add" }));
}
const removeRow = (blade: HTMLElement, name: string) => {
  let row = within(blade).getByText(name, { selector: ".font-data" }).parentElement!;
  while (!within(row).queryByRole("button", { name: "Remove" })) row = row.parentElement!;
  fireEvent.click(within(row).getByRole("button", { name: "Remove" }));
  flush();
};
function addMapping(value: string) {
  const box = screen.getByPlaceholderText(/groups claim value/);
  fireEvent.input(box, { target: { value } });
  fireEvent.keyDown(box, { key: "Enter" });
}

const listThing = (
  list: "grants" | "members" | "mappings", op: "add" | "remove", x: string, y: string,
  add: (blade: HTMLElement, name: string) => void, remove: (blade: HTMLElement, name: string) => void,
): Thing => ({
  want: op === "add" ? adding(x, y) : removing(x, y),
  async open(cell) {
    const g = await group(cell, list, op === "add" ? [] : [x, y].sort());
    const [ask, undo] = op === "add" ? [add, remove] : [remove, add];
    return {
      ...g.run,
      ask: () => ask(g.blade(), x),
      takeBack: () => undo(g.blade(), x),
      pickOther: () => {
        undo(g.blade(), x);
        ask(g.blade(), y);
      },
      someoneElse: () => void g.toggle(x),
      stored: g.names,
    };
  },
});

const things: Record<string, Thing> = {
  "a system added": {
    want: (c) => [alpha, ...adding(beta, gamma)(c)].sort(),
    async open(cell) {
      const f = await face(cell, [{ id: alpha, primary: true }]);
      return {
        ...f.run,
        ask: () => f.also(beta),
        takeBack: () => f.drop(beta),
        pickOther: async () => {
          f.drop(beta);
          await f.also(gamma);
        },
        someoneElse: () => f.toggle(beta),
        stored: f.ids,
      };
    },
  },
  "a system removed": {
    want: (c) => [alpha, ...removing(beta, gamma)(c)].sort(),
    async open(cell) {
      const f = await face(cell, [{ id: alpha, primary: true }, { id: beta, primary: false }, { id: gamma, primary: false }]);
      return {
        ...f.run,
        ask: () => f.drop(beta),
        takeBack: () => f.also(beta),
        pickOther: async () => {
          await f.also(beta);
          f.drop(gamma);
        },
        someoneElse: () => f.toggle(beta),
        stored: f.ids,
      };
    },
  },
  "the main system": {
    want: single(alpha, beta, gamma, delta),
    async open(cell) {
      const f = await face(cell, [{ id: alpha, primary: true }, { id: beta, primary: false }, { id: gamma, primary: false }, { id: delta, primary: false }]);
      const pick = (id: string) => {
        fireEvent.change(within(f.form).getByRole("combobox", { name: "Primary system" }), { target: { value: id } });
        flush();
      };
      return {
        ...f.run,
        ask: () => pick(beta),
        takeBack: () => pick(alpha),
        pickOther: () => pick(gamma),
        someoneElse: () => void (f.state.held = f.state.held.map((h) => ({ ...h, primary: h.id === delta }))),
        stored: () => f.state.held.find((h) => h.primary)?.id,
      };
    },
  },
  "a system added and made main": {
    want: (c) => {
      const main = single(alpha, beta, gamma, delta)(c);
      const also = c.action === "pick other" ? gamma : beta;
      return { systems: [alpha, also, ...(c.other ? [delta] : [])].sort(), main };
    },
    steps: (from, to) => {
      const [a, b] = [from, to] as { systems: string[]; main: string }[];
      return steps(a.systems, b.systems) + steps(a.main, b.main);
    },
    async open(cell) {
      const f = await face(cell, [{ id: alpha, primary: true }]);
      const main = (id: string) => {
        fireEvent.change(within(f.form).getByRole("combobox", { name: "Primary system" }), { target: { value: id } });
        flush();
      };
      return {
        ...f.run,
        ask: async () => {
          // Asked again, it is already there to pick.
          if (!within(f.form).queryByRole("button", { name: "Remove Beta Room" })) await f.also(beta);
          flush();
          main(beta);
        },
        takeBack: () => main(alpha),
        pickOther: async () => {
          f.drop(beta);
          await f.also(gamma);
          flush();
          main(gamma);
        },
        someoneElse: () => void (f.state.held = [...f.state.held.map((h) => ({ ...h, primary: false })), { id: delta, primary: true }]),
        stored: () => ({ systems: f.ids(), main: f.state.held.find((h) => h.primary)?.id }),
      };
    },
  },
  "a label": {
    want: single("Before", "Mine", "Newer", "Theirs"),
    async open(cell) {
      const f = await face(cell, []);
      const type = (value: string) => {
        fireEvent.input(within(f.form).getByLabelText("Label"), { target: { value } });
        flush();
      };
      return {
        ...f.run,
        ask: () => type("Mine"),
        takeBack: () => type("Before"),
        pickOther: () => type("Newer"),
        someoneElse: () => void (f.state.label = "Theirs"),
        stored: () => f.state.label,
      };
    },
  },
  "a grant added": listThing("grants", "add", "viewer", "operator", (_, r) => stageGrant(r), (_, r) => unstageGrant(r)),
  "a grant removed": listThing("grants", "remove", "viewer", "operator", (_, r) => stageGrant(r), (_, r) => unstageGrant(r)),
  "a member added": listThing("members", "add", "ann", "bob", addMember, removeRow),
  "a member removed": listThing("members", "remove", "ann", "bob", addMember, removeRow),
  "a provider group added": listThing("mappings", "add", "av-one", "av-two", (_, v) => addMapping(v), removeRow),
  "a provider group removed": listThing("mappings", "remove", "av-one", "av-two", (_, v) => addMapping(v), removeRow),
};

describe.each(Object.keys(things))("after a lost answer, %s (#4184)", (name) => {
  const thing = things[name];
  for (const cell of cells) {
    it(called(cell), async () => {
      const r = await thing.open(cell);
      await r.ask();
      flush();
      r.net.armed = true;
      await r.save();
      expect(r.closed()).toBe(false);
      r.net.down = false;
      if (cell.other) r.someoneElse();
      const before = r.stored();
      await act(r, cell.action);
      flush();
      r.server.calls.length = 0;
      await r.save();
      const sent = r.server.calls.filter((c) => c.method !== "GET").map((c) => `${c.method} ${c.path}`);
      expect({ stored: r.stored(), sent: sent.length, closed: r.closed() })
        .toEqual({ stored: thing.want(cell), sent: (thing.steps ?? steps)(before, thing.want(cell)), closed: true });
    });
  }
});

// A swap in one Save, the worst of it: the answer to the add is lost, and the
// remove has not been sent yet.
describe("after a lost answer, a swap of one system for another (#4184)", () => {
  for (const cell of cells.filter((c) => c.action === "nothing" && !c.other)) {
    it(called(cell), async () => {
      const f = await face(cell, [{ id: alpha, primary: true }]);
      await f.also(beta);
      f.drop(alpha);
      f.run.net.armed = true;
      await f.run.save();
      f.run.net.down = false;
      await f.run.save();
      expect({ stored: f.ids(), closed: f.run.closed() }).toEqual({ stored: [beta], closed: true });
    });
  }
});

// Lost twice: the retry gets no answer either, on its first or second write.
describe.each(Object.keys(things))("after two lost answers, %s (#4184)", (name) => {
  const thing = things[name];
  const twice = cells.filter((c) => c.reread && !c.other);
  for (const cell of twice) {
    for (const second of [{ skip: 0, arrived: true }, { skip: 0, arrived: false }, { skip: 1, arrived: true }, { skip: 1, arrived: false }]) {
      it(`${called(cell)}, then write ${second.skip + 1} ${second.arrived ? "stored" : "never arrived"}`, async () => {
        const net = { ...cell };
        const r = await thing.open(net);
        await r.ask();
        flush();
        r.net.armed = true;
        await r.save();
        net.arrived = second.arrived;
        r.net.armed = true;
        r.net.skip = second.skip;
        await r.save();
        r.net.armed = false;
        // Closed by the retry: there was nothing left to send, or it went through.
        if (r.closed()) {
          expect(r.stored()).toEqual(thing.want({ ...cell, action: "nothing" }));
        } else {
          await act(r, cell.action);
          flush();
          await r.save();
          expect({ stored: r.stored(), closed: r.closed() }).toEqual({ stored: thing.want(cell), closed: true });
        }
      });
    }
  }
});

it("keeps the chip of a system added and made main when the retry is refused (#4184)", async () => {
  const r = await things["a system added and made main"].open({ arrived: false, reread: true, action: "nothing", other: false });
  await r.ask();
  flush();
  r.net.armed = true;
  await r.save();
  r.net.refuse = true;
  await r.save();
  expect(screen.getByRole("button", { name: "Remove Beta Room" })).toBeTruthy();
});

// A move keeps what was staged for the other systems (#4397): an add that never
// arrived is still waiting, and the next Save sends it.
describe("after a lost Save and then a move (#4184)", () => {
  for (const arrived of [true, false]) {
    it(arrived ? "keeps the system that was stored" : "still adds the system that never arrived", async () => {
      const f = await face({ arrived, reread: true, action: "nothing", other: false }, [{ id: alpha, primary: true }]);
      await f.also(beta);
      f.run.net.armed = true;
      await f.run.save();
      fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
      fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
      await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), rooms.get(gamma)!);
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      await f.run.server.settle();
      await f.run.save();
      expect({ stored: f.ids(), closed: f.run.closed() }).toEqual({ stored: [beta, gamma].sort(), closed: true });
    });
  }
});

// Putting a removed system back another way than Also serves (#4184).
describe("after a removal that got no answer (#4184)", () => {
  async function removedBeta(arrived: boolean) {
    const f = await face({ arrived, reread: true, action: "nothing", other: false }, [{ id: alpha, primary: true }, { id: beta, primary: false }]);
    f.drop(beta);
    f.run.net.armed = true;
    await f.run.save();
    return f;
  }
  const state = (f: Awaited<ReturnType<typeof face>>) => ({ systems: f.ids(), main: f.state.held.find((h) => h.primary)?.id });
  const both = { systems: [alpha, beta].sort(), main: beta };

  for (const arrived of [true, false]) {
    const how = arrived ? "stored" : "never arrived";

    it(`${how}: the system made primary is kept`, async () => {
      const f = await removedBeta(arrived);
      // Stored, the chip is gone: it is picked again first.
      if (!within(f.form).queryByRole("option", { name: "Beta Room" })) await f.also(beta);
      flush();
      fireEvent.change(within(f.form).getByRole("combobox", { name: "Primary system" }), { target: { value: beta } });
      flush();
      await f.run.save();
      expect({ ...state(f), closed: f.run.closed() }).toEqual({ ...both, closed: true });
    });

    for (const blind of [false, true]) it(`${how}: a half-done move to it keeps it${blind ? ", read or no read" : ""}`, async () => {
      const f = await removedBeta(arrived);
      f.run.net.blind = blind;
      // The move joins Beta and makes it primary; leaving Alpha is refused.
      f.run.net.refuse = true;
      f.run.net.allow = arrived ? 2 : 1;
      fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
      fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
      await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Beta Room");
      fireEvent.click(screen.getByRole("button", { name: "Move" }));
      await f.run.server.settle();
      expect(state(f)).toEqual(both);
      f.run.net.refuse = false;
      f.run.net.down = false;
      await f.run.save();
      expect({ ...state(f), closed: f.run.closed() }).toEqual({ ...both, closed: true });
    });
  }
});

// A Move's unanswered step is as unknown as a Save's: the next Save reads before
// it closes, and stays open when it cannot (#4184).
describe("a Save after a half-done Move whose reads fail (#4184)", () => {
  const writes = ["the join", "the primary", "the leave"];
  for (const [skip, cut] of writes.entries()) {
    for (const how of ["lost", "refused"] as const) {
      // A first write refused stores nothing, so the page is not out of date.
      if (how === "refused" && skip === 0) continue;
      it(`${cut} ${how}: Save stays open until it can read`, async () => {
        const f = await face({ arrived: true, reread: false, action: "nothing", other: false }, [{ id: alpha, primary: true }, { id: delta, primary: false }]);
        if (how === "lost") {
          f.run.net.armed = true;
          f.run.net.skip = skip;
        } else {
          f.run.net.refuse = true;
          f.run.net.allow = skip;
          f.run.net.blind = true;
        }
        fireEvent.click(screen.getByRole("button", { name: "Move to..." }));
        fireEvent.click(screen.getByRole("radio", { name: "Another system" }));
        await pickInPicker(screen.getByRole("combobox", { name: "Destination" }), "Beta Room");
        fireEvent.click(screen.getByRole("button", { name: "Move" }));
        await f.run.server.settle();
        const after = structuredClone(f.state.held);
        await f.run.save();
        expect(f.run.closed()).toBe(false);
        f.run.net.down = false;
        f.run.net.refuse = false;
        await f.run.save();
        expect({ closed: f.run.closed(), held: f.state.held }).toEqual({ closed: true, held: after });
      });
    }
  }
});

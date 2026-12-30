import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, flush, render, screen, waitFor, within } from "../testing/render";
import { Show } from "solid-js";
import Groups from "./Groups";
import Users from "./Users";
import { useMe, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req, type Server } from "../testing/server";

// A Save sends what is taken away before what is added (#4385). The server
// will not let a provider group and an owner grant meet, so the other order
// refuses a swap whose end is allowed. And a Save that stops halfway must not
// leave anyone holding more than they had, or than was asked for.

afterEach(() => {
  cleanup();
  window.history.pushState({}, "", "/");
});

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const G = uuidFor("g-hd");
const U = uuidFor("u-ann");
const ISSUER = "https://idp.example.com";
const roles = ["owner", "admin", "viewer", "operator"].map((r) => ({ id: uuidFor(`r-${r}`), name: r, label: r, permissions: [] }));
const roleName = (id: string) => roles.find((r) => r.id === id)!.name;
const people = ["ann", "bob", "cat"].map((u) => ({ id: uuidFor(`u-${u}`), kind: "person", active: true, person: { username: u }, grants: [], groups: [] }));
const personName = (id: string) => people.find((p) => p.id === id)!.person.username;

type Held = { members: string[]; mappings: string[]; grants: string[] };
type Lists = keyof Held;
// One write the server does not take: refused, or lost before it arrives.
type Fault = { method: "POST" | "DELETE"; list: Lists; item?: string; how: "refused" | "lost" | "slow" };

const OWNER_GUARD = "a group an identity provider maps into may not carry an owner grant";

// `saver` makes ann the person saving, whose right to write comes only from the
// grants held here: their own, or a group's while they are a member of it.
// `sso` says ann's membership came from the provider: the last mapping takes it.
function fake(start: Partial<Held>, saver?: "user" | "group", sso = false, as = saver ? U : undefined) {
  const held: Held = { members: [], mappings: [], grants: [], ...start };
  const writes: string[] = [];
  const state: { fault?: Fault; release?: () => void } = {};
  const write = (method: "POST" | "DELETE", list: Lists, name: (req: Req) => string) => (req: Req) => {
    const item = name(req);
    const f = state.fault;
    const mayWrite = !saver || (held.grants.some((r) => r === "admin" || r === "owner") && (saver === "user" || held.members.includes("ann")));
    if (!mayWrite) return reply({ detail: "forbidden" }, 403);
    if (f && f.method === method && f.list === list && (!f.item || f.item === item)) {
      // A slow one is taken only when the test lets it go.
      if (f.how === "slow") {
        state.fault = undefined;
        return new Promise((done) => (state.release = () => done(take())));
      }
      if (f.how === "lost") throw new TypeError("network error");
      return reply({ detail: "Not allowed." }, 409);
    }
    return take();
    function take() {
    // The server's owner guard, both ways round (ADR-2361 point 4).
    if (method === "POST" && list === "mappings" && held.grants.includes("owner")) return reply({ detail: OWNER_GUARD }, 409);
    if (method === "POST" && list === "grants" && item === "owner" && held.mappings.length) return reply({ detail: OWNER_GUARD }, 409);
    writes.push(`${method} ${list} ${item}`);
    if (method === "DELETE" && !held[list].includes(item)) return reply({ detail: "not found" }, 404);
    held[list] = method === "POST" ? [...held[list], item] : held[list].filter((n) => n !== item);
    if (sso && method === "DELETE" && list === "mappings" && !held.mappings.length) held.members = held.members.filter((n) => n !== "ann");
    return reply(method === "POST" ? {} : null, method === "POST" ? 201 : 204);
    }
  };
  const grantRows = () => held.grants.map((r) => ({ id: uuidFor(`grant-${r}`), role: r, scope_kind: "all" }));
  const grantOf = (id: string) => held.grants.find((r) => uuidFor(`grant-${r}`) === id)!;
  const summary = { id: G, name: "help-desk", label: "Help Desk", member_count: 0, grant_count: 0 };
  const user = () => ({ ...people[0], grants: grantRows() });
  const server = serve({
    "/auth/me": as ? { ...me, user: { id: as, kind: "person" } } : me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/user-groups": () => ({ groups: [summary] }),
    "/user-groups/{group}": () => summary,
    "/user-groups/{group}/members": () => ({ members: held.members.map((n) => ({ user_id: uuidFor(`u-${n}`), name: n, kind: "person", source: sso && n === "ann" ? "idp" : "local", issuer: sso && n === "ann" ? ISSUER : undefined })) }),
    "POST /user-groups/{group}/members": write("POST", "members", (req) => personName((req.body as { user_id: string }).user_id)),
    "DELETE /user-groups/{group}/members/{user}": write("DELETE", "members", (req) => personName(req.params.user)),
    "/user-groups/{group}/idp-mappings": () => ({ mappings: held.mappings.map((v) => ({ id: uuidFor(`map-${v}`), claim_value: v, issuer: ISSUER })) }),
    "POST /user-groups/{group}/idp-mappings": write("POST", "mappings", (req) => (req.body as { claim_value: string }).claim_value),
    "DELETE /user-groups/{group}/idp-mappings/{mapping}": write("DELETE", "mappings", (req) => held.mappings.find((v) => uuidFor(`map-${v}`) === req.params.mapping)!),
    "/user-groups/{group}/grants": () => ({ grants: grantRows() }),
    "POST /user-groups/{group}/grants": write("POST", "grants", (req) => roleName((req.body as { role: string }).role)),
    "DELETE /user-groups/{group}/grants/{grant}": write("DELETE", "grants", (req) => grantOf(req.params.grant)),
    "/users": () => ({ users: [user(), ...people.slice(1)] }),
    "/users/{id}": () => user(),
    "/users/{id}/identity-links": { links: [] },
    "/users/{id}/sessions": { sessions: [] },
    "POST /users/{id}/grants": write("POST", "grants", (req) => roleName((req.body as { role: string }).role)),
    "DELETE /users/{id}/grants/{grant}": write("DELETE", "grants", (req) => grantOf(req.params.grant)),
    "/roles": { roles, permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  });
  return { held, writes, state, server };
}

async function open(page: "group" | "user", server: Server) {
  const Page = () => {
    const who = useMe();
    return <Show when={who.data}>{page === "group" ? <Groups /> : <Users />}</Show>;
  };
  window.history.pushState({}, "", `/?open=${page === "group" ? G : U}&edit=1`);
  render(() => <Page />);
  await server.settle();
  await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeTruthy());
}

const blade = () => document.querySelector<HTMLElement>("aside[data-blade]")!;
const save = async (server: Server) => {
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await server.settle();
};
const closed = () => screen.queryByRole("button", { name: "Save" }) === null;

const addGrant = (role: string) => {
  const box = screen.getByRole("combobox", { name: "Add a grant" });
  for (const v of [role, "all"]) {
    fireEvent.input(box, { target: { value: v } });
    fireEvent.keyDown(box, { key: "Enter" });
  }
  flush();
};
const removeGrant = (role: string) => {
  fireEvent.click(screen.getByRole("button", { name: `Remove ${role} @ all` }));
  flush();
};
const addMember = (name: string) => {
  const select = [...blade().querySelectorAll("select")].find((s) => s.options[0]?.textContent === "Add a member...")!;
  fireEvent.change(select, { target: { value: uuidFor(`u-${name}`) } });
  flush();
  fireEvent.click(within(select.parentElement!).getByRole("button", { name: "Add" }));
  flush();
};
const removeRow = (name: string) => {
  let row = within(blade()).getByText(name, { selector: ".font-data" }).parentElement!;
  while (!within(row).queryByRole("button", { name: "Remove" })) row = row.parentElement!;
  fireEvent.click(within(row).getByRole("button", { name: "Remove" }));
  flush();
};
const addMapping = (value: string) => {
  const box = screen.getByPlaceholderText(/groups claim value/);
  fireEvent.input(box, { target: { value } });
  fireEvent.keyDown(box, { key: "Enter" });
  flush();
};

// The page says why beside Save, or in a toast once the blade is gone.
const says = (text: RegExp) => waitFor(() => expect(document.body.textContent).toMatch(text));

describe("a group swaps an owner grant and a provider group in one Save (#4385)", () => {
  it("takes the owner grant away, then adds the provider group", async () => {
    const f = fake({ grants: ["owner"] });
    await open("group", f.server);
    removeGrant("owner");
    addMapping("helpdesk");
    await save(f.server);
    expect(f.writes).toEqual(["DELETE grants owner", "POST mappings helpdesk"]);
    expect(closed()).toBe(true);
  });

  it("takes the provider group away, then adds the owner grant", async () => {
    const f = fake({ mappings: ["helpdesk"] });
    await open("group", f.server);
    removeRow("helpdesk");
    addGrant("owner");
    await save(f.server);
    expect(f.writes).toEqual(["DELETE mappings helpdesk", "POST grants owner"]);
    expect(closed()).toBe(true);
  });

  it("refuses a mix that ends with both, and says what was saved", async () => {
    const f = fake({ grants: ["viewer"] });
    await open("group", f.server);
    removeGrant("viewer");
    addGrant("owner");
    addMapping("helpdesk");
    await save(f.server);
    expect(f.held).toEqual({ members: [], mappings: ["helpdesk"], grants: [] });
    expect(closed()).toBe(false);
    await says(/Saved the grant removals and the provider groups, but the server refused the grants: .*may not carry an owner grant/);
  });
});

// What was saved is the removal, not the list: its addition never went.
describe("a Save stopped after its removals says only they were saved (#4385)", () => {
  it("a refused member addition", async () => {
    const f = fake({ mappings: ["old"], grants: ["viewer"] });
    await open("group", f.server);
    removeRow("old");
    addMapping("new");
    removeGrant("viewer");
    addGrant("operator");
    addMember("bob");
    f.state.fault = { method: "POST", list: "members", how: "refused" };
    await save(f.server);
    await says(/Saved the provider group removals and the grant removals, but the server refused the members: /);
  });

  it("a refused grant addition on a user", async () => {
    const f = fake({ grants: ["viewer"] });
    await open("user", f.server);
    removeGrant("viewer");
    addGrant("operator");
    f.state.fault = { method: "POST", list: "grants", how: "refused" };
    await save(f.server);
    await says(/Saved the grant removals, but the server refused the grants: /);
  });
});

// Every kind of change at once: one of each taken away, one of each added.
const everything = async () => {
  const f = fake({ members: ["ann"], mappings: ["old"], grants: ["viewer"] });
  await open("group", f.server);
  removeRow("ann");
  addMember("bob");
  removeRow("old");
  addMapping("new");
  removeGrant("viewer");
  addGrant("operator");
  return f;
};
const asked: Held = { members: ["bob"], mappings: ["new"], grants: ["operator"] };

describe("a group Save sends all it takes away before anything it adds (#4385)", () => {
  it("sends the removals first", async () => {
    const f = await everything();
    await save(f.server);
    expect(f.writes).toEqual([
      "DELETE members ann", "DELETE mappings old", "DELETE grants viewer",
      "POST members bob", "POST mappings new", "POST grants operator",
    ]);
    expect(f.held).toEqual(asked);
  });

  const faults: Fault[] = (["DELETE", "POST"] as const).flatMap((method) =>
    (["members", "mappings", "grants"] as const).flatMap((list) =>
      (["refused", "lost"] as const).map((how) => ({ method, list, how }))));

  for (const fault of faults) {
    it(`${fault.method} ${fault.list} ${fault.how}: nothing extra is held, and a second Save finishes`, async () => {
      const f = await everything();
      f.state.fault = fault;
      await save(f.server);
      expect(closed()).toBe(false);
      // A removal that did not go through stops every addition.
      if (fault.method === "DELETE") expect(f.writes.filter((w) => w.startsWith("POST"))).toEqual([]);
      // Otherwise only what was asked for has been added.
      else for (const list of ["members", "mappings", "grants"] as const) {
        expect(f.held[list].filter((n) => !asked[list].includes(n))).toEqual([]);
      }
      f.state.fault = undefined;
      await save(f.server);
      expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: asked });
    });
  }
});

describe("a user's grants Save takes away before it adds (#4385)", () => {
  const staged = async () => {
    const f = fake({ grants: ["viewer"] });
    await open("user", f.server);
    removeGrant("viewer");
    addGrant("operator");
    return f;
  };

  it("sends the removal first", async () => {
    const f = await staged();
    await save(f.server);
    expect(f.writes).toEqual(["DELETE grants viewer", "POST grants operator"]);
  });

  for (const how of ["refused", "lost"] as const) {
    it(`a removal ${how} adds nothing, and a second Save finishes`, async () => {
      const f = await staged();
      f.state.fault = { method: "DELETE", list: "grants", how };
      await save(f.server);
      expect(f.held.grants).toEqual(["viewer"]);
      expect(closed()).toBe(false);
      f.state.fault = undefined;
      await save(f.server);
      expect({ closed: closed(), grants: f.held.grants }).toEqual({ closed: true, grants: ["operator"] });
    });
  }
});

// The saver keeps the right to finish: their own access is added to before it
// is taken from (#4385). Removals first would leave them with neither.
describe("a Save that changes the saver's own access adds first (#4385)", () => {
  const onlyGrant = async () => {
    const f = fake({ grants: ["admin"] }, "user");
    await open("user", f.server);
    removeGrant("admin");
    addGrant("operator");
    return f;
  };

  it("swaps the only grant that lets them give grants", async () => {
    const f = await onlyGrant();
    await save(f.server);
    expect(f.writes).toEqual(["POST grants operator", "DELETE grants admin"]);
    expect({ closed: closed(), grants: f.held.grants }).toEqual({ closed: true, grants: ["operator"] });
  });

  for (const how of ["refused", "lost"] as const) {
    it(`holds both and says so when the removal is ${how}, then finishes`, async () => {
      const f = await onlyGrant();
      f.state.fault = { method: "DELETE", list: "grants", how };
      await save(f.server);
      expect(f.held.grants).toEqual(["admin", "operator"]);
      await says(how === "refused" ? /Saved the grants, but the server refused the grant removals: / : /Saved the grants\. No answer about the grant removals: /);
      f.state.fault = undefined;
      await save(f.server);
      expect({ closed: closed(), grants: f.held.grants }).toEqual({ closed: true, grants: ["operator"] });
    });

    it(`takes nothing away when the addition is ${how}`, async () => {
      const f = await onlyGrant();
      f.state.fault = { method: "POST", list: "grants", how };
      await save(f.server);
      expect(f.held.grants).toEqual(["admin"]);
      f.state.fault = undefined;
      await save(f.server);
      expect({ closed: closed(), grants: f.held.grants }).toEqual({ closed: true, grants: ["operator"] });
    });
  }

  // A group the saver is in, their one source of rights.
  const mine = async () => {
    const f = fake({ members: ["ann", "cat"], mappings: ["old"], grants: ["admin"] }, "group");
    await open("group", f.server);
    removeRow("cat");
    addMember("bob");
    removeRow("old");
    addMapping("new");
    removeGrant("admin");
    addGrant("operator");
    return f;
  };
  const after: Held = { members: ["ann", "bob"], mappings: ["new"], grants: ["operator"] };

  it("adds to their own group before it takes from it", async () => {
    const f = await mine();
    await save(f.server);
    // What cannot touch their access still goes first.
    expect(f.writes).toEqual([
      "DELETE members cat", "DELETE mappings old",
      "POST members bob", "POST mappings new", "POST grants operator",
      "DELETE grants admin",
    ]);
    expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: after });
  });

  for (const method of ["POST", "DELETE"] as const) {
    for (const list of ["members", "mappings", "grants"] as const) {
      for (const how of ["refused", "lost"] as const) {
        it(`own group, ${method} ${list} ${how}: a second Save finishes`, async () => {
          const f = await mine();
          f.state.fault = { method, list, how };
          await save(f.server);
          expect(closed()).toBe(false);
          // An addition that did not go through takes none of their access.
          if (method === "POST") expect(f.held.grants).toContain("admin");
          f.state.fault = undefined;
          await save(f.server);
          expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: after });
        });
      }
    }
  }

  // Leaving the group takes their rights with it, so it goes last of all.
  it("takes their own membership away last", async () => {
    const f = fake({ members: ["ann", "cat"], mappings: ["old"], grants: ["admin"] }, "group");
    await open("group", f.server);
    removeRow("ann");
    removeRow("cat");
    removeRow("old");
    addMember("bob");
    await save(f.server);
    expect(f.writes).toEqual(["DELETE members cat", "DELETE mappings old", "POST members bob", "DELETE members ann"]);
    expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: { members: ["bob"], mappings: [], grants: ["admin"] } });
  });

  // cat is leaving, so cat never holds what the group is being given.
  for (const how of ["refused", "lost"] as const) {
    it(`never gives a leaving member the new grant, removal ${how}`, async () => {
      const f = fake({ members: ["ann", "cat"], grants: ["admin"] }, "group");
      await open("group", f.server);
      removeRow("cat");
      addGrant("owner");
      f.state.fault = { method: "DELETE", list: "members", how };
      await save(f.server);
      expect(f.held).toEqual({ members: ["ann", "cat"], mappings: [], grants: ["admin"] });
    });
  }

  // Their membership came from SSO, so removing the last mapping removes them.
  it("sends an SSO member's mapping removal after the grant removals", async () => {
    const f = fake({ members: ["ann"], mappings: ["old"], grants: ["admin", "viewer"] }, "group", true);
    await open("group", f.server);
    removeRow("old");
    removeGrant("viewer");
    addGrant("operator");
    await save(f.server);
    expect(f.writes).toEqual(["POST grants operator", "DELETE grants viewer", "DELETE mappings old"]);
    expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: { members: [], mappings: [], grants: ["admin", "operator"] } });
  });

  // Removing the last mapping already takes them out: asking again is refused.
  it("does not remove an SSO member's row the mapping removal already took", async () => {
    const f = fake({ members: ["ann"], mappings: ["old"] }, undefined, true, U);
    await open("group", f.server);
    removeRow("old");
    removeRow("ann");
    await save(f.server);
    expect(f.writes).toEqual(["DELETE mappings old"]);
    expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: { members: [], mappings: [], grants: [] } });
  });

  // The new mapping keeps them in, so removing the old one takes nothing: it
  // goes while they still hold the right to remove it.
  it("swaps an SSO member's mapping and their only grant in one Save", async () => {
    const f = fake({ members: ["ann"], mappings: ["old"], grants: ["admin"] }, "group", true);
    await open("group", f.server);
    removeRow("old");
    addMapping("new");
    removeGrant("admin");
    addGrant("operator");
    await save(f.server);
    expect(f.writes).toEqual(["POST mappings new", "POST grants operator", "DELETE mappings old", "DELETE grants admin"]);
    expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: { members: ["ann"], mappings: ["new"], grants: ["operator"] } });
  });

  // An owner grant and a provider group take away first, but leaving the group
  // still goes last: the server's rule does not need it early.
  const swaps: [Partial<Held>, () => void][] = [
    [{ members: ["ann"], grants: ["owner"] }, () => { removeGrant("owner"); addMapping("new"); }],
    [{ members: ["ann"], mappings: ["old"] }, () => { removeRow("old"); addGrant("owner"); }],
  ];
  for (const [start, stage] of swaps) {
    it(`takes their own membership away last in a swap of ${"grants" in start ? "owner for a provider group" : "a provider group for owner"}`, async () => {
      // Their rights come from elsewhere, so the whole Save can be taken.
      const g = fake({ ...start }, undefined, false, U);
      await open("group", g.server);
      stage();
      removeRow("ann");
      await save(g.server);
      expect(g.writes.at(-1)).toBe("DELETE members ann");
      expect(closed()).toBe(true);
    });
  }


  // #4385: every new grant the server will hold beside the old ones goes in
  // first. Only owner and a provider group swap removal first.
  const orders = [
    {
      name: "owner for a provider group",
      start: { members: ["ann"], grants: ["owner"] },
      stage: () => { removeGrant("owner"); addGrant("admin"); addMapping("new"); },
      order: ["POST grants admin", "DELETE grants owner", "POST mappings new"],
      end: { members: ["ann"], mappings: ["new"], grants: ["admin"] },
    },
    {
      name: "a provider group for owner",
      start: { members: ["ann"], mappings: ["old"], grants: ["admin"] },
      stage: () => { removeRow("old"); addGrant("owner"); addGrant("operator"); removeGrant("admin"); },
      order: ["POST grants operator", "DELETE mappings old", "POST grants owner", "DELETE grants admin"],
      end: { members: ["ann"], mappings: [], grants: ["operator", "owner"] },
    },
  ];
  for (const swap of orders) {
    const faultAt = (write: string, how: Fault["how"]): Fault => {
      const [method, list, item] = write.split(" ");
      return { method: method as Fault["method"], list: list as Lists, item, how };
    };
    it(`swaps ${swap.name} in this order in their own group`, async () => {
      const f = fake(swap.start, "group");
      await open("group", f.server);
      swap.stage();
      await save(f.server);
      expect(f.writes).toEqual(swap.order);
      expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: swap.end });
    });
    swap.order.forEach((write, i) => {
      it(`sends nothing after a slow "${write}" until it answers (${swap.name})`, async () => {
        const f = fake(swap.start, "group");
        await open("group", f.server);
        swap.stage();
        f.state.fault = faultAt(write, "slow");
        await save(f.server);
        expect(f.writes).toEqual(swap.order.slice(0, i));
        f.state.release!();
        await f.server.settle();
        expect(f.writes).toEqual(swap.order);
        expect(f.held).toEqual(swap.end);
      });
      for (const how of ["refused", "lost"] as const) {
        it(`stops at a ${how} "${write}", and a second Save finishes (${swap.name})`, async () => {
          const f = fake(swap.start, "group");
          await open("group", f.server);
          swap.stage();
          f.state.fault = faultAt(write, how);
          await save(f.server);
          expect(f.writes).toEqual(swap.order.slice(0, i));
          expect(f.held.grants.filter((r) => r === "admin" || r === "owner")).not.toEqual([]);
          f.state.fault = undefined;
          await save(f.server);
          expect({ closed: closed(), held: f.held }).toEqual({ closed: true, held: swap.end });
        });
      }
    });
    it(`keeps a right to finish at every step (${swap.name})`, async () => {
      for (const write of swap.order) {
        const f = fake(swap.start, "group");
        await open("group", f.server);
        swap.stage();
        f.state.fault = faultAt(write, "refused");
        await save(f.server);
        expect(f.held.grants.filter((r) => r === "admin" || r === "owner"), write).not.toEqual([]);
        cleanup();
      }
    });
  }

});

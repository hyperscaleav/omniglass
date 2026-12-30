import { afterEach, describe, expect, it } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { Show } from "solid-js";
import Groups from "./Groups";
import Users from "./Users";
import { useMe, type Me } from "../lib/auth";
import { type User } from "../lib/users";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Server, type Req } from "../testing/server";

// A save is a chain of calls (#4184). When a later one is refused, what landed
// is stored: the page says so, shows it, and the next Save sends only the rest.
// The fake server here keeps what it accepts, and refuses what a real one would.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const G = uuidFor("g-hd");
const ALICE = uuidFor("u-alice");
const roles = ["owner", "viewer", "operator"].map((n) => ({ id: uuidFor(`r-${n}`), name: n, label: n, permissions: [] }));
type Grant = { id: string; role: string; scope_kind: string };
const grant = (role: string): Grant => ({ id: uuidFor(`g-${role}`), role, scope_kind: "all" });
const conflict = (detail: string) => reply({ title: "Conflict", status: 409, detail }, 409);
// The answer is lost on the way back: what was stored stays stored.
const lost = (): never => {
  throw new TypeError("network error");
};

type Store = {
  label: string;
  mappings: { id: string; claim_value: string; issuer: string }[];
  grants: Grant[];
  // Roles the server will not grant.
  refuse: Set<string>;
  refuseLabel: boolean;
  loseMapping: boolean;
  // The label is stored, its answer is lost, and nothing can be read after.
  loseLabel: boolean;
  down: boolean;
  // The next grant write is stored, its answer is lost, and the network drops.
  loseGrant: boolean;
  // How many more reads of the grants answer.
  grantReads: number;
  // The next grant write is stored and its answer lost; reads go on.
  loseAnswer: boolean;
};

function fake(over: Partial<Store> = {}) {
  const s: Store = { label: "Help Desk", mappings: [], grants: [], refuse: new Set(), refuseLabel: false, loseMapping: false, loseLabel: false, down: false, loseGrant: false, grantReads: Infinity, loseAnswer: false, ...over };
  const answer = <T,>(body: T): T => {
    if (s.loseAnswer) {
      s.loseAnswer = false;
      return lost();
    }
    if (!s.loseGrant) return body;
    s.loseGrant = false;
    s.down = true;
    return lost();
  };
  const addGrant = (req: Req) => {
    if (s.down) return lost();
    const roleId = (req.body as { role: string }).role;
    const role = roles.find((r) => r.id === roleId)!.name;
    // Two roles of one name are two roles, and only the row's id tells the rows apart.
    const given: Grant = { ...grant(role), ...(roleId === uuidFor(`r-${role}`) ? {} : { id: uuidFor(`g-${roleId}`) }) };
    if (s.refuse.has(role)) return conflict(`no ${role} grant here`);
    if (s.grants.some((g) => g.id === given.id)) return conflict("that grant already exists");
    s.grants = [...s.grants, given];
    return answer(reply(given, 201));
  };
  const dropGrant = (req: Req) => {
    if (s.down) return lost();
    if (!s.grants.some((g) => g.id === req.params.grant)) return reply({ title: "Not Found", status: 404, detail: "grant not found" }, 404);
    s.grants = s.grants.filter((g) => g.id !== req.params.grant);
    return answer(reply(null, 204));
  };
  const group = () => ({ id: G, name: "help-desk", label: s.label, member_count: 0, grant_count: s.grants.length });
  const alice = (): User => ({ id: ALICE, kind: "person", active: true, person: { username: "alice", email: "alice@example.com", label: s.label }, grants: s.grants as User["grants"], groups: [] });
  const read = <T,>(body: T): T => (s.down ? lost() : body);
  const grants = <T,>(body: () => T): T => (s.grantReads-- <= 0 ? lost() : read(body()));
  const keepLabel = (value: string) => {
    if (s.down) lost();
    s.label = value;
    if (s.loseLabel) {
      s.loseLabel = false;
      s.down = true;
      return lost();
    }
  };
  const server = serve({
    "/auth/me": me,
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/user-groups": () => read({ groups: [group()] }),
    "/user-groups/{group}": () => read(group()),
    "PATCH /user-groups/{group}": (req: Req) => {
      if (s.refuseLabel) return conflict("that label is taken");
      keepLabel((req.body as { label: string }).label);
      return group();
    },
    "/user-groups/{group}/members": { members: [] },
    "/user-groups/{group}/idp-mappings": () => read({ mappings: s.mappings }),
    "POST /user-groups/{group}/idp-mappings": (req: Req) => {
      const claim_value = (req.body as { claim_value: string }).claim_value;
      if (s.mappings.some((m) => m.claim_value === claim_value)) return conflict("the group already maps that claim value from that issuer");
      const m = { id: uuidFor(`m-${claim_value}`), claim_value, issuer: "https://idp.example.com" };
      s.mappings = [...s.mappings, m];
      if (s.loseMapping) {
        s.loseMapping = false;
        return lost();
      }
      return reply(m, 201);
    },
    "/user-groups/{group}/grants": () => grants(() => ({ grants: s.grants })),
    "POST /user-groups/{group}/grants": addGrant,
    "DELETE /user-groups/{group}/grants/{grant}": dropGrant,
    "/users": () => grants(() => ({ users: [alice()] })),
    "/users/{id}": () => grants(alice),
    "PATCH /users/{id}": (req: Req) => {
      keepLabel((req.body as { label: string }).label);
      return alice();
    },
    "/users/{id}/sessions": { sessions: [] },
    "/users/{id}/identity-links": { links: [] },
    "POST /users/{id}/grants": addGrant,
    "DELETE /users/{id}/grants/{grant}": dropGrant,
    "/roles": { roles, permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  });
  return { s, server };
}

function Known(props: { page: "groups" | "users" }) {
  const who = useMe();
  return <Show when={who.data}>{props.page === "groups" ? <Groups /> : <Users />}</Show>;
}

async function open(page: "groups" | "users", over: Partial<Store> = {}) {
  window.history.pushState({}, "", page === "groups" ? `/?open=${G}&edit=1` : `/?u=${ALICE}&edit=1`);
  const { s, server } = fake(over);
  render(() => <Known page={page} />);
  await server.settle();
  await waitFor(() => expect(screen.getByText("Save")).toBeTruthy());
  return { s, server };
}

const stage = (role: string) => {
  const box = screen.getByRole("combobox", { name: "Add a grant" });
  for (const v of [role, "all"]) {
    fireEvent.input(box, { target: { value: v } });
    fireEvent.keyDown(box, { key: "Enter" });
  }
};
const mapping = (value: string) => {
  const box = screen.getByPlaceholderText(/groups claim value/);
  fireEvent.input(box, { target: { value } });
  fireEvent.keyDown(box, { key: "Enter" });
};
const label = (value: string) => fireEvent.input(screen.getByPlaceholderText("Field Crew"), { target: { value } });
const press = async (server: Server, name = "Save") => {
  fireEvent.click(screen.getByRole("button", { name }));
  await server.settle();
};
const blade = () => document.querySelector<HTMLElement>("aside[data-blade]")!;
const says = () => within(blade()).queryAllByRole("alert").map((a) => a.textContent);
const writes = (server: Server) => server.calls.filter((c) => c.method !== "GET").map((c) => `${c.method} ${c.path.split("/").pop()}`);
const saved = () => screen.queryByRole("button", { name: "Save" }) === null;

afterEach(() => window.history.pushState({}, "", "/"));

describe("a group save that is refused part way (#4184)", () => {
  it("says what was saved, and the corrected save sends only the rest", async () => {
    const { s, server } = await open("groups", { refuse: new Set(["owner"]) });
    mapping("av-support");
    stage("owner");
    await press(server);
    expect(says()).toEqual(["Saved the provider groups, but the server refused the grants: no owner grant here"]);
    fireEvent.click(screen.getByLabelText("Remove staged owner @ all"));
    stage("viewer");
    server.calls.length = 0;
    await press(server);
    expect(writes(server)).toEqual(["POST grants"]);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer"]);
    expect(saved()).toBe(true);
  });

  it("says only the reason when the first call is refused, and keeps everything staged", async () => {
    const { s, server } = await open("groups", { refuseLabel: true });
    label("Crew");
    mapping("av-support");
    await press(server);
    expect(says()).toEqual(["that label is taken"]);
    expect(s.mappings).toEqual([]);
    s.refuseLabel = false;
    await press(server);
    expect(s.label).toBe("Crew");
    expect(s.mappings.map((m) => m.claim_value)).toEqual(["av-support"]);
  });

  it("shows what landed after Cancel", async () => {
    const { server } = await open("groups", { refuse: new Set(["owner"]) });
    label("Crew");
    mapping("av-support");
    stage("owner");
    await press(server);
    expect(says()).toEqual(["Saved the label and the provider groups, but the server refused the grants: no owner grant here"]);
    await press(server, "Cancel");
    expect(within(blade()).getByText("av-support")).toBeTruthy();
    expect(blade().textContent).toContain("Crew");
    expect(within(blade()).queryByText(/owner @ all/)).toBeNull();
  });

  it("goes through on the next try after an answer is lost", async () => {
    const { s, server } = await open("groups", { loseMapping: true });
    mapping("av-support");
    stage("viewer");
    await press(server);
    expect(says()[0]).toMatch(/may or may not have been saved/);
    server.calls.length = 0;
    await press(server);
    expect(writes(server)).toEqual(["POST grants"]);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer"]);
    expect(saved()).toBe(true);
  });

  it("does not add back a provider group someone removed after it was saved", async () => {
    const { s, server } = await open("groups", { refuse: new Set(["owner"]) });
    mapping("av-support");
    stage("owner");
    await press(server);
    s.mappings = [];
    s.refuse.clear();
    server.calls.length = 0;
    await press(server);
    expect(writes(server)).toEqual(["POST grants"]);
    expect(s.mappings).toEqual([]);
  });

  it("sends a label typed back between the two tries", async () => {
    const { s, server } = await open("groups", { refuse: new Set(["owner"]) });
    label("Crew");
    stage("owner");
    await press(server);
    label("Help Desk");
    fireEvent.click(screen.getByLabelText("Remove staged owner @ all"));
    await press(server);
    expect(s.label).toBe("Help Desk");
  });
});

describe.each(["groups", "users"] as const)("grants on the %s page (#4184)", (page) => {
  it("sends only the second of two grants after it was refused", async () => {
    const { s, server } = await open(page, { refuse: new Set(["operator"]) });
    stage("viewer");
    stage("operator");
    await press(server);
    expect(says()).toEqual(["Saved part of the grants, but the server refused the rest: no operator grant here"]);
    s.refuse.clear();
    server.calls.length = 0;
    await press(server);
    expect(writes(server)).toEqual(["POST grants"]);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer", "operator"]);
    expect(saved()).toBe(true);
  });

  it("goes through on the next try after someone else gave the same grant", async () => {
    const { s, server } = await open(page);
    stage("viewer");
    s.grants = [grant("viewer")];
    await press(server);
    expect(says()).toEqual(["that grant already exists"]);
    await press(server);
    expect(saved()).toBe(true);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer"]);
  });

  it("goes through on the next try after someone else took the grant away", async () => {
    const { s, server } = await open(page, { grants: [grant("viewer")] });
    fireEvent.click(screen.getByLabelText("Remove viewer @ all"));
    s.grants = [];
    await press(server);
    expect(says()).toEqual(["grant not found"]);
    await press(server);
    expect(saved()).toBe(true);
  });
});

describe("a label typed back after a lost answer the page could not read past (#4184)", () => {
  for (const page of ["groups", "users"] as const) {
    it(`is sent (${page})`, async () => {
      const { s, server } = await open(page, { loseLabel: true });
      const box = () => (page === "groups" ? screen.getByPlaceholderText("Field Crew") : within(blade()).getByDisplayValue(typed));
      let typed = "Help Desk";
      const type = (value: string) => {
        fireEvent.input(box(), { target: { value } });
        typed = value;
      };
      type("Service Desk");
      await press(server);
      expect(s.label).toBe("Service Desk");
      s.down = false;
      type("Help Desk");
      await press(server);
      expect(s.label).toBe("Help Desk");
    });
  }
});

// A write with no answer leaves that thing unknown until a read made after it
// works. A Save until then stops; it never closes as saved (#4184).
describe.each(["groups", "users"] as const)("an undo after a lost answer on the %s page (#4184)", (page) => {
  it("takes back the grant it added", async () => {
    const { s, server } = await open(page, { loseGrant: true });
    stage("viewer");
    await press(server);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer"]);
    fireEvent.click(screen.getByLabelText("Remove staged viewer @ all"));
    await press(server);
    expect(saved()).toBe(false);
    expect(says()[0]).toMatch(/could not be reached/i);
    s.down = false;
    await press(server);
    expect(s.grants).toEqual([]);
    expect(saved()).toBe(true);
  });

  it("gives back the grant it took away", async () => {
    const { s, server } = await open(page, { grants: [grant("viewer")], loseGrant: true });
    fireEvent.click(screen.getByLabelText("Remove viewer @ all"));
    await press(server);
    expect(s.grants).toEqual([]);
    fireEvent.click(screen.getByLabelText("Restore viewer @ all"));
    await press(server);
    expect(saved()).toBe(false);
    s.down = false;
    await press(server);
    expect(s.grants.map((g) => g.role)).toEqual(["viewer"]);
    expect(saved()).toBe(true);
  });
});

it("takes back a provider group removed after its answer was lost (#4184)", async () => {
  const { s, server } = await open("groups");
  const stored = { id: uuidFor("m-av-support"), claim_value: "av-support", issuer: "https://idp.example.com" };
  server.set("POST /user-groups/{group}/idp-mappings", () => {
    s.mappings = [stored];
    s.down = true;
    return lost();
  });
  server.set("DELETE /user-groups/{group}/idp-mappings/{mapping}", () => {
    s.mappings = [];
    return reply(null, 204);
  });
  mapping("av-support");
  await press(server);
  fireEvent.click(within(blade()).getByRole("button", { name: "Remove" }));
  await press(server);
  expect(saved()).toBe(false);
  s.down = false;
  await press(server);
  expect(s.mappings).toEqual([]);
  expect(saved()).toBe(true);
});

describe("a label put back after two Saves that got nowhere (#4184)", () => {
  for (const page of ["groups", "users"] as const) {
    it(`is sent once the network returns (${page})`, async () => {
      const { s, server } = await open(page, { loseLabel: true });
      let typed = "Help Desk";
      const type = (value: string) => {
        const box = page === "groups" ? screen.getByPlaceholderText("Field Crew") : within(blade()).getByDisplayValue(typed);
        fireEvent.input(box, { target: { value } });
        typed = value;
      };
      type("Service Desk");
      await press(server);
      type("Help Desk");
      await press(server);
      expect(saved()).toBe(false);
      s.down = false;
      await press(server);
      expect(s.label).toBe("Help Desk");
    });
  }
});

// A stored grant names its role only. Where two roles share the name, the page
// cannot tell which is held, so it never gives, takes or keeps one without a
// word (#4184).
describe.each(["groups", "users"] as const)("a role name two roles share, on the %s page (#4184)", (page) => {
  const twin = { id: uuidFor("r-operator-local"), name: "operator", label: "Operator (ours)", permissions: [] };
  afterEach(() => {
    if (roles.includes(twin)) roles.splice(roles.indexOf(twin), 1);
  });
  const save = async (server: Server) => {
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await server.settle();
  };
  const writes = (server: Server) => server.calls.filter((c) => c.method !== "GET" && c.path.includes("grants"));
  const open_ = () => !!screen.queryByRole("button", { name: "Save" });
  const says = (text: string) => expect(document.body.textContent).toContain(text);
  const given = "Two roles are named operator, so this grant was not given back. Add it again from the list.";
  const taken = "Two roles are named operator, so this grant was not taken away. Remove it from the list.";

  async function unansweredRevokeUndone() {
    roles.push(twin);
    const o = await open(page, { grants: [grant("operator")], loseGrant: true });
    fireEvent.click(screen.getByRole("button", { name: "Remove operator @ all" }));
    await save(o.server);
    // The revoke is stored; the page has not read it, so Restore is offered.
    expect(o.s.grants).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Restore operator @ all" }));
    o.s.down = false;
    o.server.calls.length = 0;
    return o;
  }

  it("sends nothing after an unanswered revoke is undone, and says so", async () => {
    const { server } = await unansweredRevokeUndone();
    await save(server);
    expect(writes(server)).toEqual([]);
    says(given);
    expect(screen.queryByRole("button", { name: "Restore operator @ all" })).toBeNull();
    await save(server);
    expect(open_()).toBe(false);
  });

  const pickOurs = () => {
    const box = screen.getByRole("combobox", { name: "Add a grant" });
    for (const v of ["ours", "all"]) {
      fireEvent.input(box, { target: { value: v } });
      fireEvent.keyDown(box, { key: "Enter" });
    }
  };
  const posted = (server: Server) => writes(server).map((c) => [c.method, (c.body as { role_id?: string; role?: string } | undefined)?.role]);

  // Restore names no role the page can find, and the other one picked beside it
  // must not bring a guess along.
  it("never guesses which role to give back beside the other one picked", async () => {
    const { s, server } = await unansweredRevokeUndone();
    pickOurs();
    await save(server);
    says(given);
    expect(writes(server)).toEqual([]);
    await save(server);
    expect(posted(server)).toEqual([["POST", twin.id]]);
    expect(s.grants.map((g) => g.id)).toEqual([uuidFor(`g-${twin.id}`)]);
  });

  it("sends only the other one picked after an unanswered revoke", async () => {
    roles.push(twin);
    const { s, server } = await open(page, { grants: [grant("operator")], loseGrant: true });
    fireEvent.click(screen.getByRole("button", { name: "Remove operator @ all" }));
    await save(server);
    pickOurs();
    s.down = false;
    server.calls.length = 0;
    await save(server);
    expect(posted(server)).toEqual([["POST", twin.id]]);
    expect(open_()).toBe(false);
  });

  // The first read is the one Save makes; the page's own, after it, fails.
  for (const failing of ["once", "for good"] as const) {
    it(`stays open while the page cannot read the grant gone, failing ${failing}`, async () => {
      const { s, server } = await unansweredRevokeUndone();
      s.grantReads = 1;
      await save(server);
      says(given);
      if (failing === "once") s.grantReads = Infinity;
      await save(server);
      expect(open_()).toBe(true);
      // Reading still fails: the next Save that can read says it again.
      if (failing === "for good") {
        s.grantReads = Infinity;
        await save(server);
      }
      says(given);
      expect(screen.queryByRole("button", { name: "Remove operator @ all" })).toBeNull();
      await save(server);
      expect(open_()).toBe(false);
      expect(writes(server)).toEqual([]);
    });
  }

  for (const [read, then] of [["read", "taken back"], ["not read", "taken back"], ["read", "swapped for the other"], ["not read", "swapped for the other"]] as const) {
    it(`says an added grant was not taken away: ${then}, page ${read}`, async () => {
      roles.push(twin);
      const { s, server } = await open(page, {});
      stage("operator");
      if (read === "read") {
        // Stored, its answer lost, and the reads go on working.
        s.loseAnswer = true;
      } else s.loseGrant = true;
      await save(server);
      expect(s.grants.map((g) => g.role)).toEqual(["operator"]);
      fireEvent.click(screen.getByRole("button", { name: "Remove staged operator @ all" }));
      if (then === "swapped for the other") {
        const box = screen.getByRole("combobox", { name: "Add a grant" });
        for (const v of ["ours", "all"]) {
          fireEvent.input(box, { target: { value: v } });
          fireEvent.keyDown(box, { key: "Enter" });
        }
      }
      s.down = false;
      server.calls.length = 0;
      await save(server);
      says(taken);
      expect(writes(server)).toEqual([]);
      expect(s.grants.map((g) => g.role)).toEqual(["operator"]);
      // The stored one is on the page to take away.
      fireEvent.click(screen.getByRole("button", { name: "Remove operator @ all" }));
      await save(server);
      // What is taken away goes before what is added (#4385).
      expect(writes(server).map((c) => c.method)).toEqual(then === "taken back" ? ["DELETE"] : ["DELETE", "POST"]);
      expect(document.body.textContent).not.toContain(taken);
    });
  }
});

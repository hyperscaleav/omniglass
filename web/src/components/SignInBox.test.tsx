import "@testing-library/jest-dom/vitest";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { query, useBeforeLeave, useLocation, useNavigate } from "@solidjs/router";
import { fireEvent, renderRoutes, screen, waitFor, within } from "../testing/render";
import { reply, serve, type Server, type Table, marked } from "../testing/server";
import { api, setPageOverHandler, setUnauthorizedHandler } from "../api/client";
import { can, dropUser, meQuery, rejoin, useMe, type Me } from "../lib/auth";
import { useRevokeSession } from "../lib/sessions";
import { noQuestion, resetGate, watchOtherTabs } from "../lib/session_gate";
import { actingAs, impersonate, pageOver, stopImpersonating } from "../lib/impersonation";
import { uuidFor } from "../lib/testids";
import { describeError } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import { createClock } from "../lib/clock";
import { Toaster, clearToasts, toast } from "./ui/Toast";
import Login from "../pages/Login";
import AppRoot from "./AppRoot";
import FlatList from "./FlatList";
import Sidebar from "./Sidebar";
import ForceChangePassword from "./ForceChangePassword";
import { AuthGuard } from "./AuthGuard";
import { comeBack } from "../testing/tab";

// A session that ends while somebody is working (#4194): the sign-in box opens
// over the page, holds the page still, and gives it back only to the person it
// belongs to. The page here is a small one, a field, a Save and a polled number,
// inside the console's real root, guard and router.
const fresh = vi.hoisted(() => vi.fn((_to?: string) => new Promise<never>(() => {})));
vi.mock("../lib/session_gate", async (original) => ({ ...(await original<object>()), loadFresh: fresh }));

const ann: Me = { user: { id: "u-ann", kind: "person" }, person: { username: "ann" }, permissions: ["*:*"], fleet_permissions: ["*:*"], grants: [] };
const bob: Me = { ...ann, user: { id: "u-bob", kind: "person" }, person: { username: "ann" } };
const refusal = () => reply({ status: 401, title: "Unauthorized", detail: "unauthenticated" }, 401);

const get = api.GET as unknown as (path: string) => Promise<{ data?: unknown; error?: unknown }>;

// The session the fake server holds: nobody's is a 401 everywhere.
let session: Me | null = null;
const signedIn = (answer: (r: { body: unknown }) => unknown) => (r: { body: unknown }) => (session ? answer(r) : refusal());

const countQuery = query(async () => {
  const { data, error } = await get("/healthz");
  if (error) throw error;
  return (data as { n: number }).n;
}, "test-count");

function Work() {
  const [typed, setTyped] = createSignal("");
  const [said, setSaid] = createSignal("");
  const count = useRead(countQuery, undefined, { refetchInterval: 20 });
  const now = createClock(20);
  async function save() {
    const { error } = await api.POST("/vendors", { body: { name: typed() } as never });
    setSaid(error ? describeError(error) : `saved ${typed()}`);
  }
  return (
    <main>
      <input aria-label="Name" value={typed()} onInput={(e) => setTyped(e.currentTarget.value)} />
      <button onClick={save}>Save</button>
      <output data-testid="said">{said()}</output>
      <output data-testid="count">{count.data}</output>
      <output data-testid="now">{now()}</output>
    </main>
  );
}

let n = 0;
function open(table: Table = {}, page = Work): Server {
  const server = serve({
    "/auth/me": signedIn(() => session),
    "/auth/status": { bootstrapped: true, lab: false, sso_providers: [] },
    "POST /auth/login": (r) => {
      const { username, password } = r.body as { username: string; password: string };
      if (password !== "right") return refusal();
      session = username === "bob" ? bob : ann;
      return reply(null, 204);
    },
    "POST /auth/logout": () => {
      session = null;
      return reply(null, 204);
    },
    "/healthz": signedIn(() => ({ n: ++n })),
    "POST /vendors": signedIn((r) => r.body),
    ...table,
  });
  setUnauthorizedHandler(dropUser);
  setPageOverHandler(pageOver);
  const shell = () => <AuthGuard>{page()}<Toaster /></AuthGuard>;
  renderRoutes([{ path: "/login", component: Login }, { path: "*", component: shell }], { root: AppRoot });
  return server;
}

const box = () => screen.findByRole("dialog", { name: "Your session ended" });
const type = (label: string, value: string, at: { getByLabelText: typeof screen.getByLabelText } = screen) =>
  fireEvent.input(at.getByLabelText(label), { target: { value } });
async function signIn(username: string, password = "right") {
  const b = within(await box());
  type("Username", username, b);
  type("Password", password, b);
  fireEvent.click(b.getByRole("button", { name: "Sign in" }));
}
async function work(table?: Table) {
  const server = open(table);
  await screen.findByLabelText("Name");
  await waitFor(() => expect(screen.getByTestId("count").textContent).not.toBe(""));
  type("Name", "Acme");
  return server;
}
// polled steps the clock by hand past several of the page's polls, then lets what
// they sent come to rest. Every poll due has fired by then, however slow the machine.
async function polled(server: Server) {
  await vi.advanceTimersByTimeAsync(100);
  await server.settle();
}

beforeEach(() => {
  // The page's polls and its clock run on this one. It moves with real time, so
  // waitFor still runs, until a test steps it.
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"], shouldAdvanceTime: true });
  session = ann;
  n = 0;
  fresh.mockClear();
  localStorage.clear();
  window.history.pushState({}, "", "/vendors");
});
afterEach(() => {
  vi.useRealTimers();
  clearToasts();
  setUnauthorizedHandler(() => {});
});

describe("a session that ends while somebody is working", () => {
  it("keeps what they typed, and Save works once they sign in again", async () => {
    const server = await work();
    session = null;
    fireEvent.click(screen.getByText("Save"));
    expect(await box()).toHaveAccessibleDescription(/Sign in again to carry on.*still here/);
    expect(window.location.pathname).toBe("/vendors");
    await signIn("ann");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    // The refused save was not sent again by itself, and says so.
    await waitFor(() => expect(screen.getByTestId("said")).toHaveTextContent("Your session ended, so this was not saved. Try again."));
    expect(server.callsTo("POST", "/vendors")).toHaveLength(1);
    fireEvent.click(screen.getByText("Save"));
    await waitFor(() => expect(screen.getByTestId("said")).toHaveTextContent("saved Acme"));
    expect(fresh).not.toHaveBeenCalled();
  });

  it("opens one box however many requests are refused at once", async () => {
    await work();
    session = null;
    await Promise.all([1, 2, 3, 4].map(() => void get("/healthz")));
    fireEvent.click(screen.getByText("Save"));
    await box();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
  });

  it("says a wrong password in the box and stays shut", async () => {
    await work();
    session = null;
    await signIn("ann", "wrong");
    expect(await within(await box()).findByRole("alert")).toHaveTextContent("Invalid username or password.");
  });

  it("puts everything but the box out of reach, what is added later included", async () => {
    await work();
    session = null;
    const b = await box();
    const reachable = (el: Element) => !el.closest("[inert]");
    expect(reachable(screen.getByLabelText("Name"))).toBe(false);
    expect(reachable(b)).toBe(true);
    const late = document.body.appendChild(document.createElement("div"));
    await waitFor(() => expect(reachable(late)).toBe(false));
    // The console's shortcuts listen on the window, which inert does not stop.
    const heard = vi.fn();
    window.addEventListener("keydown", heard);
    fireEvent.keyDown(within(b).getByLabelText("Username"), { key: "k", ctrlKey: true });
    fireEvent.keyDown(document.body, { key: "k", ctrlKey: true });
    fireEvent.keyDown(within(b).getByLabelText("Username"), { key: "Escape" });
    expect(heard).not.toHaveBeenCalled();
    window.removeEventListener("keydown", heard);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await signIn("ann");
    await waitFor(() => expect(reachable(screen.getByLabelText("Name"))).toBe(true));
    expect(reachable(late)).toBe(true);
    late.remove();
  });

  it("asks the server nothing by itself, though the last person known was its own", async () => {
    const stop = watchOtherTabs({ same: rejoin });
    const server = await work();
    session = null;
    await box();
    await server.settle();
    const sent = server.calls.length;
    void get("/approvals");
    await polled(server);
    expect(server.calls.length).toBe(sent);
    stop();
  });

  it("sends nothing and shows nothing new while the box is open, then carries on", async () => {
    let answer!: (r: Response) => void;
    const server = await work({ "/approvals": () => new Promise((r) => (answer = r)) });
    const landed = vi.fn();
    void get("/approvals").then(landed);
    await waitFor(() => expect(answer).toBeDefined());
    session = null;
    await box();
    await server.settle();
    const sent = server.calls.length;
    const shown = [screen.getByTestId("count").textContent, screen.getByTestId("now").textContent];
    // An answer from before the session ended waits too.
    answer(Response.json(marked({ approvals: [] })));
    document.dispatchEvent(new Event("visibilitychange"));
    await polled(server);
    expect(server.calls.length).toBe(sent);
    expect([screen.getByTestId("count").textContent, screen.getByTestId("now").textContent]).toEqual(shown);
    expect(landed).not.toHaveBeenCalled();
    await signIn("ann");
    await waitFor(() => expect(landed).toHaveBeenCalled());
    await waitFor(() => expect(screen.getByTestId("count").textContent).not.toBe(shown[0]));
  });

  it("does not open again for a refusal of the session that already ended", async () => {
    let answer!: (r: Response) => void;
    let asks = 0;
    const server = await work({ "/approvals": () => (asks++ ? { approvals: [] } : new Promise((r) => (answer = r))) });
    const landed = vi.fn();
    void get("/approvals").then(landed);
    await waitFor(() => expect(answer).toBeDefined());
    session = null;
    await signIn("ann");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    answer(refusal());
    await waitFor(() => expect(landed).toHaveBeenCalledWith(expect.objectContaining({ data: marked({ approvals: [] }) })));
    expect(server.callsTo("GET", "/approvals")).toHaveLength(2);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not finish a save by itself that was under way when the session ended", async () => {
    // The save reads first, as the Configure form does, and writes after.
    const twoStep = () => {
      const [said, setSaid] = createSignal("");
      const save = async () => {
        await get("/approvals");
        const { error } = await api.POST("/vendors", { body: { name: "Acme" } as never });
        setSaid(error ? describeError(error) : "saved");
      };
      return <main><button onClick={save}>Save</button><output data-testid="said">{said()}</output></main>;
    };
    // The read takes a while once they are back, and they press something meanwhile.
    let read!: () => void;
    const slow = () => new Promise((r) => (read = () => r({ approvals: [] })));
    const server = open({ "/approvals": signedIn(slow) }, twoStep);
    const save = await screen.findByText("Save");
    session = null;
    fireEvent.click(save);
    await signIn("ann");
    await waitFor(() => expect(read).toBeDefined());
    fireEvent.pointerDown(document.body);
    read();
    await waitFor(() => expect(screen.getByTestId("said")).toHaveTextContent("this was not saved. Try again."));
    expect(server.callsTo("POST", "/vendors")).toHaveLength(0);
    await server.settle();
    const before = read;
    fireEvent.click(save);
    await waitFor(() => expect(read).not.toBe(before));
    read();
    await waitFor(() => expect(screen.getByTestId("said")).toHaveTextContent(/^saved$/));
  });

  it("goes to the sign-in page, with no box, when they end the session they are on", async () => {
    // A read is refused before the answer to the revoke lands.
    let answer!: () => void;
    const Ending = () => {
      const revoke = useRevokeSession();
      return <><Work /><button onClick={() => void revoke({ id: "s-1", current: true })}>Revoke</button></>;
    };
    const server = open({
      "POST /auth/me/sessions/s-1:revoke": () => ((session = null), new Promise((r) => (answer = () => r(reply(null, 204))))),
    }, Ending);
    fireEvent.click(await screen.findByText("Revoke"));
    const reads = server.callsTo("GET", "/healthz").length;
    await waitFor(() => expect(server.callsTo("GET", "/healthz").length).toBeGreaterThan(reads));
    await polled(server);
    expect(screen.queryByRole("dialog")).toBeNull();
    answer();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
  });

  // A create drawer is a dialog of its own, drawn from what the person may do.
  const NewVendor = () => {
    const me = useMe();
    return (
      <FlatList<{ id: string }>
        config={{
          entity: { name: "vendor", plural: "vendors" },
          rows: () => [],
          loading: () => false,
          error: () => null,
          filterKeys: [],
          filterPlaceholder: "",
          columns: [],
          empty: "None.",
          create: can(me.data, "vendor", "create")
            ? { label: "New vendor", can: () => can(me.data, "vendor", "create"), body: () => <input aria-label="Name" /> }
            : undefined,
        }}
      />
    );
  };
  it.each([
    ["nothing about them changed", ann],
    ["their access changed meanwhile", { ...ann, permissions: ["vendor:*", "*:read"], fleet_permissions: ["vendor:*", "*:read"] }],
  ])("keeps an open drawer and what is typed in it when %s", async (_, after) => {
    const server = open({
      "POST /auth/login": () => {
        session = { ...after };
        return reply(null, 204);
      },
    }, NewVendor);
    fireEvent.click(await screen.findByRole("button", { name: "New vendor" }));
    const field = await screen.findByLabelText("Name");
    type("Name", "Acme");
    session = null;
    void get("/healthz");
    const b = await box();
    // The drawer hides from a screen reader what is outside it; not this box.
    await server.settle();
    expect(b.closest("[aria-hidden='true']")).toBeNull();
    expect(screen.getAllByRole("dialog")).toEqual([b]);
    await signIn("ann");
    await waitFor(() => expect(b).not.toBeInTheDocument());
    await server.settle();
    expect(screen.getByLabelText("Name")).toBe(field);
    expect(field).toHaveValue("Acme");
  });

  it("opens when it is /auth/me that hears the session ended", async () => {
    await work({ "/healthz": { n: 1 } });
    session = null;
    void revalidated(meQuery.key);
    expect(await box()).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
  });
});

describe("who the page is given back to", () => {
  // Nothing of the page may go out or move once somebody else is signed in.
  async function expectFresh(server: Server, act: () => Promise<void>) {
    await act();
    await waitFor(() => expect(fresh).toHaveBeenCalledWith(undefined));
    const sent = server.calls.filter((c) => !c.path.startsWith("/auth/")).length;
    await polled(server);
    expect(server.calls.filter((c) => !c.path.startsWith("/auth/")).length).toBe(sent);
    expect(screen.getByLabelText("Name").closest("[inert]")).not.toBeNull();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  }

  it("loads the page fresh for a different person, told apart by id and not by name", async () => {
    const server = await work();
    session = null;
    await expectFresh(server, () => signIn("bob"));
  });

  it("loads it fresh for a guest, even after a guest", async () => {
    session = { ...ann, read_only: true };
    const server = await work({
      "/auth/status": { bootstrapped: true, guest_enabled: true, sso_providers: [] },
      "POST /auth/guest": () => {
        session = { ...ann, read_only: true };
        return reply({ token: "t" });
      },
    });
    session = null;
    await expectFresh(server, async () => {
      const b = within(await box());
      expect(b.queryByText(/still here/)).toBeNull();
      fireEvent.click(b.getByRole("button", { name: "Sign in as guest" }));
    });
  });

  it("loads it fresh for a machine user, whose token several people may hold", async () => {
    const machine: Me = { ...ann, user: { id: uuidFor("robot"), kind: "machine" }, person: undefined, machine: { name: "robot" } };
    session = machine;
    const server = await work({
      "/auth/me/sessions": () => ({ sessions: [{ id: "s", current: true }] }),
      "POST /auth/login": () => {
        session = machine;
        return reply(null, 204);
      },
    });
    session = null;
    await expectFresh(server, () => signIn("robot"));
  });

  it("loads it fresh when the page was somebody being impersonated", async () => {
    // Impersonating loads the page again as the target, whose id a real sign-in shares.
    serve({ "POST /users/{id}:impersonate": { token: "ogp_act", mode: "act_as" } });
    expect((await impersonate("u-ann", "ann", "act_as")).ok).toBe(true);
    resetGate();
    const server = await work();
    expect(actingAs()).not.toBeNull();
    session = null;
    await expectFresh(server, () => signIn("ann"));
    expect(actingAs()).toBeNull();
    expect(localStorage.getItem("og-token-real")).toBeNull();
  });

  async function withToken(token: string, current: boolean) {
    const server = await work({ "/auth/me/sessions": signedIn(() => ({ sessions: [{ id: "s1", current }] })) });
    session = null;
    const b = within(await box());
    fireEvent.click(b.getByText("Use a bearer token instead"));
    type("Bearer token", token, b);
    session = ann;
    fireEvent.click(b.getByRole("button", { name: "Sign in" }));
    return server;
  }

  it("opens no box when an admin stops impersonating, and keeps the admin's own token", async () => {
    localStorage.setItem("og-token", "imp-stop");
    localStorage.setItem("og-token-real", "admin-own");
    localStorage.setItem("og-user-real", "u-admin");
    localStorage.setItem("og-impersonating", JSON.stringify({ target: "ann", mode: "act_as" }));
    let answer!: () => void;
    const server = await work({ "/auth/me/sessions": { sessions: [] }, "POST /auth/me:stopImpersonation": () => ((session = null), new Promise((r) => (answer = () => r(reply(null, 204))))) });
    const stopped = stopImpersonating();
    const reads = server.callsTo("GET", "/healthz").length;
    await waitFor(() => expect(server.callsTo("GET", "/healthz").length).toBeGreaterThan(reads));
    await polled(server);
    expect(screen.queryByRole("dialog")).toBeNull();
    answer();
    await stopped;
    expect(localStorage.getItem("og-token")).toBe("admin-own");
    expect(localStorage.getItem("og-user")).toBe("u-admin");
  });

  it.each([
    ["an ended View as or Act as session opens no box, and goes back to the admin's own view", true],
    ["any other refusal still opens it", false],
  ])("%s", async (_n, ended) => {
    localStorage.setItem("og-token", "imp-end");
    localStorage.setItem("og-token-real", "admin-own");
    localStorage.setItem("og-user-real", "u-admin");
    localStorage.setItem("og-impersonating", JSON.stringify({ target: "ann", mode: "view_as" }));
    let over = false;
    const refuse = () => reply(ended ? { status: 401, type: "urn:omniglass:impersonation-ended" } : { status: 401 }, 401);
    const server = await work({
      "/auth/me/sessions": { sessions: [] },
      "/healthz": () => (over ? refuse() : { n: ++n }),
      "POST /vendors": () => (over ? refuse() : {}),
    });
    over = true;
    fireEvent.click(screen.getByText("Save"));
    if (!ended) {
      await box();
      expect(fresh).not.toHaveBeenCalled();
      return;
    }
    await waitFor(() => expect(fresh).toHaveBeenCalledExactlyOnceWith("/web"));
    await polled(server);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(server.callsTo("POST", "/vendors").length).toBeLessThan(2);
    expect(localStorage.getItem("og-token")).toBe("admin-own");
    expect(localStorage.getItem("og-user")).toBe("u-admin");
  });

  it("gives it back for the person's own token", async () => {
    await withToken("ogp_own", true);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    expect(fresh).not.toHaveBeenCalled();
  });

  it("loads it fresh for a token that answers as them but is not theirs", async () => {
    await withToken("ogp_acting", false);
    await waitFor(() => expect(fresh).toHaveBeenCalled());
  });

  it("loads it fresh for an agent's token", async () => {
    const server = await work({ "/auth/me/sessions": { sessions: [{ id: "s1", current: true }] } });
    session = null;
    await expectFresh(server, async () => {
      server.set("/auth/me", { ...ann, agent: "helper" });
      await signIn("ann");
    });
  });

  it("stays shut when it cannot read who signed in", async () => {
    const server = await work();
    session = null;
    const b = await box();
    server.set("/auth/me", () => reply({ status: 500 }, 500));
    await signIn("ann");
    expect(await within(b).findByRole("alert")).toHaveTextContent("Could not reach the server.");
    expect(screen.getByLabelText("Name").closest("[inert]")).not.toBeNull();
  });
});

describe("the sign-in page and the box", () => {
  it("shows the sign-in page, and no box, to somebody who opens a page signed out", async () => {
    session = null;
    open();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
    expect(window.location.pathname).toBe("/login");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("warns in the box, and not on the page, that single sign-on loses the typing", async () => {
    const status = { bootstrapped: true, sso_providers: ["default"] };
    const words = "SSO leaves this page. What you typed will be lost.";
    await work({ "/auth/status": status });
    session = null;
    const sso = await within(await box()).findByRole("button", { name: "Sign in with SSO" });
    expect(sso).toHaveAccessibleDescription(words);
    fireEvent.click(sso);
    await waitFor(() => expect(fresh).toHaveBeenCalledWith("/auth/oidc/start/default"));
  });

  it("offers single sign-on in the box though the page could not read that it is there", async () => {
    let up = false;
    await work({ "/auth/status": () => (up ? { bootstrapped: true, sso_providers: ["corp"] } : reply({}, 500)) });
    up = true;
    session = null;
    void get("/healthz");
    const b = within(await box());
    expect(await b.findByRole("button", { name: "Sign in with SSO" })).toBeInTheDocument();
    await waitFor(() => expect(b.getByLabelText("Username")).toHaveFocus());
  });

  it.each([
    ["gets no answer", () => Promise.reject(new TypeError("Failed to fetch"))],
    ["answers a server error", () => reply({ status: 503 }, 503)],
  ])("does not leave for single sign-on, or stop the other tabs, when the server %s", async (_n, answer) => {
    const status = { bootstrapped: true, lab: false, sso_providers: ["default"] };
    const server = await work({ "/auth/status": status });
    session = null;
    const b = within(await box());
    const sso = await b.findByRole("button", { name: "Sign in with SSO" });
    server.set("/auth/status", answer);
    fireEvent.click(sso);
    expect(await b.findByRole("alert")).toHaveTextContent("Could not reach the server.");
    expect(localStorage.getItem("og-user")).toBe("u-ann");
    expect(fresh).not.toHaveBeenCalled();
  });

  it("gives the sign-in page no such warning", async () => {
    session = null;
    open({ "/auth/status": { bootstrapped: true, sso_providers: ["default"] } });
    expect(await screen.findByRole("button", { name: "Sign in with SSO" })).not.toHaveAccessibleDescription();
  });
});

describe("Back and Forward under the box", () => {
  it("leave the page, its address and its typing in place, and ask nothing", async () => {
    window.history.pushState({}, "", "/products");
    const question = vi.fn();
    const Guarded = () => {
      const navigate = useNavigate();
      useBeforeLeave(question);
      return <><Work /><button onClick={() => navigate("/vendors")}>Go</button><p data-testid="at">{useLocation().pathname}</p></>;
    };
    const server = open({}, Guarded);
    fireEvent.click(await screen.findByText("Go"));
    await waitFor(() => expect(screen.getByTestId("at")).toHaveTextContent("/vendors"));
    type("Name", "Acme");
    session = null;
    await box();
    question.mockClear();
    const here = window.history.state as unknown;
    const undone = vi.spyOn(window.history, "go");
    // Twice, as a person who sees nothing happen does.
    window.history.back();
    window.history.back();
    await waitFor(() => expect(undone).toHaveBeenCalled());
    await waitFor(() => expect(window.history.state).toEqual(here));
    await server.settle();
    expect(window.history.state).toEqual(here);
    expect(window.location.pathname).toBe("/vendors");
    expect(question).not.toHaveBeenCalled();
    expect(screen.getByTestId("at")).toHaveTextContent("/vendors");
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    // A return trip the browser drops is made again.
    undone.mockImplementationOnce(() => {});
    window.history.back();
    await waitFor(() => expect(window.history.state).not.toEqual(here));
    await waitFor(() => expect(window.history.state).toEqual(here));
    await signIn("ann");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    window.history.back();
    await waitFor(() => expect(screen.getByTestId("at")).toHaveTextContent("/products"));
  });

  it("ask before the browser leaves the console, but not for a fresh load", async () => {
    await work();
    const leaving = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
    expect(leaving()).toBe(true);
    session = null;
    await box();
    expect(leaving()).toBe(false);
    noQuestion();
    expect(leaving()).toBe(true);
  });
});

describe("a change of person in another tab", () => {
  // What the other tab writes, and the event the browser sends this one for it.
  const other = (id: string) => {
    localStorage.setItem("og-user", id);
    window.dispatchEvent(new StorageEvent("storage", { key: "og-user", newValue: id }));
  };
  let stop = () => {};
  beforeEach(() => void (stop = watchOtherTabs({ fresh: () => void fresh(), same: rejoin })));
  afterEach(() => stop());

  it("stops this one as soon as somebody signs out, and gives it back to the same person", async () => {
    const server = await work();
    other("");
    await box();
    await server.settle();
    const sent = server.calls.length;
    fireEvent.click(screen.getByText("Save"));
    await polled(server);
    expect(server.calls.length).toBe(sent);
    other("u-ann");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    expect(server.callsTo("POST", "/vendors")).toHaveLength(0);
    expect(fresh).not.toHaveBeenCalled();
  });

  it("holds a save that is pressed before this tab has had the news", async () => {
    const server = await work();
    localStorage.setItem("og-user", "");
    session = bob;
    fireEvent.click(screen.getByText("Save"));
    await box();
    await polled(server);
    expect(server.callsTo("POST", "/vendors")).toHaveLength(0);
    other("u-bob");
    expect(fresh).toHaveBeenCalled();
    await polled(server);
    expect(server.callsTo("POST", "/vendors")).toHaveLength(0);
  });

  it.each([
    ["the answer is lost", () => Promise.reject(new TypeError("Failed to fetch"))],
    ["nobody is signed in", () => refusal()],
  ])("stays shut when it is told it is the same person but %s", async (_n, answer) => {
    const server = await work();
    other("");
    await box();
    server.set("/auth/me", answer);
    other("u-ann");
    await polled(server);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(server.callsTo("GET", "/auth/me").length).toBeGreaterThan(1);
  });

  it("does not take up again while someone is signing in", async () => {
    const server = await work();
    other("");
    await box();
    let answer!: () => void;
    server.set("/auth/me", () => new Promise((r) => (answer = () => r(ann))));
    other("u-ann");
    await waitFor(() => expect(answer).toBeDefined());
    localStorage.setItem("og-user", "");
    answer();
    await polled(server);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});

describe("a sign-in in another tab that does not finish", () => {
  // Another tab: its own copy of the modules over the same storage. What it
  // writes reaches this page as the browser sends it, after the write.
  let b: Auth;
  let bGate: typeof import("../lib/session_gate");
  beforeAll(async () => {
    vi.resetModules();
    // Not the file's mocked gate, which is this page's own.
    vi.doUnmock("../lib/session_gate");
    b = await import("../lib/auth");
    bGate = await import("../lib/session_gate");
  });
  let stop = () => {};
  beforeEach(() => {
    bGate.resetGate();
    stop = watchOtherTabs({ fresh: () => void fresh(), same: rejoin });
  });
  afterEach(() => {
    stop();
    vi.restoreAllMocks();
  });
  // inOtherTab runs what the other tab does, and hands this page a storage event
  // for each write. At once, not as a task: jsdom does not draw a box that a
  // timer's event asks for (the browser specs hold the real order).
  async function inOtherTab<T>(run: () => Promise<T>): Promise<T | undefined> {
    const set = Storage.prototype.setItem;
    const spy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, key: string, value: string) {
      const was = this.getItem(key);
      set.call(this, key, value);
      if (was !== value) window.dispatchEvent(new StorageEvent("storage", { key, newValue: value }));
    });
    try {
      return await run().catch(() => undefined);
    } finally {
      spy.mockRestore();
    }
  }
  it("is a second tab with a gate of its own", () => {
    expect(bGate.resetGate).not.toBe(resetGate);
  });
  const lost = () => Promise.reject(new TypeError("Failed to fetch"));
  const down = () => reply({ status: 503, detail: "unavailable" }, 503);
  type Auth = typeof import("../lib/auth");
  const password = (a: Auth) => a.useLogin()("ann", "right");
  const carriesOn = async (server: Server) => {
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    expect(localStorage.getItem("og-user")).toBe("u-ann");
    expect(fresh).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Save"));
    await waitFor(() => expect(server.callsTo("POST", "/vendors")).toHaveLength(1));
  };

  it.each([
    ["a password sign-in got no answer", "POST /auth/login", lost, password],
    ["a password sign-in got a server error", "POST /auth/login", down, password],
    ["a guest sign-in got no answer", "POST /auth/guest", lost, (a: Auth) => a.useGuestLogin()()],
    ["a token sign-in got no answer", "/auth/me", lost, (a: Auth) => a.useTokenLogin()("ogp_x")],
    ["a token sign-in got a server error", "/auth/me", down, (a: Auth) => a.useTokenLogin()("ogp_x")],
  ])("does not stop this one: %s", async (_n, route, answer, attempt) => {
    const server = await work();
    server.set(route, answer);
    await inOtherTab(() => attempt(b));
    server.set("/auth/me", () => session);
    await carriesOn(server);
  });

  it("does not stop this one though the server cannot be reached for anything, twice", async () => {
    const server = await work();
    server.set("POST /auth/login", lost);
    server.set("/auth/me", lost);
    await inOtherTab(() => password(b));
    await inOtherTab(() => password(b));
    server.set("/auth/me", () => session);
    await carriesOn(server);
  });

  // These sit above the tests that end in a fresh load: the mocked one never
  // returns, so a rejoin it cut off would hold every later one.
  // A tab signed in by a stored token alone: the server knows nobody without it.
  // Each test its own: the console remembers whose a token was for as long as
  // the page lives.
  let mine = "";
  let tokens = 0;
  const byToken = () => ([mine, "ogp_theirs"].includes(localStorage.getItem("og-token") ?? "") ? session : refusal());
  async function tokenTab() {
    mine = `ogp_mine_${++tokens}`;
    localStorage.setItem("og-token", mine);
    // The token is the person's own, as the server lists it.
    const server = await work({ "/auth/me": byToken, "/auth/me/sessions": { sessions: [{ id: "s1", current: true }] } });
    return server;
  }
  const trying = (token: string) => b.useTokenLogin()(token);
  // heldBack keeps the other tab's reads of who it is waiting until the test
  // answers them. This tab's own, with its token back, are answered at once.
  function heldBack(server: Server) {
    const answer: { refuse: () => void; lose: () => void }[] = [];
    server.set("/auth/me", () =>
      localStorage.getItem("og-token") === mine
        ? session
        : new Promise((r, no) => answer.push({ refuse: () => r(refusal()), lose: () => no(new TypeError("Failed to fetch")) })));
    return answer;
  }
  const givesBack = async (server: Server) => {
    server.set("/auth/me", byToken);
    await carriesOn(server);
    expect(localStorage.getItem("og-token")).toBe(mine);
  };

  it("does not stop a tab signed in by a token: a refused token", async () => {
    const server = await tokenTab();
    const r = await inOtherTab(() => trying("ogp_wrong"));
    expect(r).toMatchObject({ ok: false, message: "That token is not valid." });
    await givesBack(server);
  });

  it("does not stop a tab signed in by a token: a token with no answer", async () => {
    const server = await tokenTab();
    server.set("/auth/me", lost);
    await inOtherTab(() => trying("ogp_wrong"));
    await givesBack(server);
  });

  it.each([
    ["first to last", [0, 1]],
    ["last to first", [1, 0]],
  ])("puts the earlier token back after two refused tokens, answered %s", async (_n, order) => {
    const server = await tokenTab();
    const answer = heldBack(server);
    await inOtherTab(async () => {
      const out: Promise<unknown>[] = [];
      for (const t of ["ogp_one", "ogp_two"]) {
        out.push(trying(t));
        await waitFor(() => expect(answer).toHaveLength(out.length));
      }
      for (const i of order) {
        answer[i].refuse();
        await out[i];
      }
    });
    await givesBack(server);
  });

  it.each(["refuse", "lose"] as const)("keeps the token another tab signed in with meanwhile (%s)", async (how) => {
    const server = await tokenTab();
    const answer = heldBack(server);
    await inOtherTab(async () => {
      const out = trying("ogp_wrong").catch(() => {});
      await waitFor(() => expect(answer).toHaveLength(1));
      server.set("/auth/me", byToken);
      expect(await trying("ogp_theirs")).toEqual({ ok: true });
      answer[0][how]();
      await out;
    });
    expect(localStorage.getItem("og-token")).toBe("ogp_theirs");
  });

  // Stored by a tab whose sign-in this one knows nothing of.
  it.each(["refuse", "lose"] as const)("never writes over a token stored since (%s)", async (how) => {
    const server = await tokenTab();
    const answer = heldBack(server);
    await inOtherTab(async () => {
      const out = trying("ogp_wrong").catch(() => {});
      await waitFor(() => expect(answer).toHaveLength(1));
      localStorage.setItem("og-token", "ogp_theirs");
      answer[0][how]();
      await out;
    });
    expect(localStorage.getItem("og-token")).toBe("ogp_theirs");
  });

  it("carries on once the last of two sign-ins that got no answer is over", async () => {
    const server = await work();
    const fail: (() => void)[] = [];
    server.set("POST /auth/login", () => new Promise((_r, no) => fail.push(() => no(new TypeError("Failed to fetch")))));
    await inOtherTab(async () => {
      const first = password(b).catch(() => {});
      await waitFor(() => expect(fail).toHaveLength(1));
      const second = password(b).catch(() => {});
      await waitFor(() => expect(fail).toHaveLength(2));
      fail[0]();
      await first;
      expect(localStorage.getItem("og-user")).toBe("");
      fail[1]();
      await second;
    });
    await carriesOn(server);
  });

  it("stays stopped when one of two sign-ins was taken and not read", async () => {
    const server = await work();
    const answer: ((r: unknown) => void)[] = [];
    server.set("POST /auth/login", () => new Promise((r) => answer.push(r)));
    server.set("/auth/me", lost);
    await inOtherTab(async () => {
      const first = password(b).catch(() => {});
      await waitFor(() => expect(answer).toHaveLength(1));
      const second = password(b).catch(() => {});
      await waitFor(() => expect(answer).toHaveLength(2));
      answer[0](reply(null, 204));
      await first;
      answer[1](down());
      await second;
    });
    expect(localStorage.getItem("og-user")).toBe("");
  });

  it("forgets an Act as once a password sign-in is taken, and not before", async () => {
    const server = await work();
    const acting = '{"target":"bob","mode":"act_as"}';
    localStorage.setItem("og-impersonating", acting);
    localStorage.setItem("og-token", "ogp_as_x");
    server.set("/auth/me/sessions", { sessions: [] });
    server.set("POST /auth/login", lost);
    await inOtherTab(() => password(b));
    expect(localStorage.getItem("og-impersonating")).toBe(acting);
    server.set("POST /auth/login", () => reply(null, 204));
    await inOtherTab(() => password(b));
    expect(localStorage.getItem("og-impersonating")).toBeNull();
  });

  // Two tabs trying tokens at once: neither token was ever taken, so neither may
  // be left as this page's.
  it("puts back the token from before the first of two token sign-ins", async () => {
    const server = await work();
    server.set("/auth/me/sessions", { sessions: [] });
    localStorage.setItem("og-token", "ogp_mine");
    const fail: (() => void)[] = [];
    server.set("/auth/me", () => new Promise((_r, no) => fail.push(() => no(new TypeError("Failed to fetch")))));
    await inOtherTab(async () => {
      const first = b.useTokenLogin()("ogp_one").catch(() => {});
      await waitFor(() => expect(fail).toHaveLength(1));
      const second = b.useTokenLogin()("ogp_two").catch(() => {});
      await waitFor(() => expect(fail).toHaveLength(2));
      fail[0]();
      await first;
      fail[1]();
      await second;
    });
    expect(localStorage.getItem("og-token")).toBe("ogp_mine");
    expect(localStorage.getItem("og-user")).toBe("u-ann");
  });

  // A guest's cookie comes with the answer's head: losing the rest loses nothing.
  it("stays stopped when a guest sign-in's answer breaks off after it started", async () => {
    const server = await work();
    server.set("POST /auth/guest", () => new Response(new ReadableStream({ start: (c) => c.error(new TypeError("reset")) }), { headers: { "Content-Type": "application/json" } }));
    server.set("/auth/me", lost);
    await inOtherTab(() => b.useGuestLogin()());
    expect(localStorage.getItem("og-user")).toBe("");
  });

  it("does not take away a token another tab stored while the password was out", async () => {
    const server = await work();
    let answer!: () => void;
    server.set("POST /auth/login", () => new Promise((r) => (answer = () => r(reply(null, 204)))));
    server.set("/auth/me/sessions", { sessions: [] });
    await inOtherTab(async () => {
      const out = password(b);
      await waitFor(() => expect(answer).toBeDefined());
      localStorage.setItem("og-token", "ogp_newer");
      answer();
      // It reads who it is with that token, is not sure of them, and loads fresh,
      // which never ends.
      await waitFor(() => expect(fresh).toHaveBeenCalled());
      void out;
    });
    expect(localStorage.getItem("og-token")).toBe("ogp_newer");
  });

  it("does not come back on an old sign-in's silence once a tab has left for single sign-on", async () => {
    const server = await work();
    let fail!: () => void;
    server.set("POST /auth/login", () => new Promise((_r, no) => (fail = () => no(new TypeError("Failed to fetch")))));
    await inOtherTab(async () => {
      const out = password(b).catch(() => {});
      await waitFor(() => expect(fail).toBeDefined());
      bGate.leavingToSignIn();
      fail();
      await out;
    });
    expect(localStorage.getItem("og-user")).toBe("");
  });

  it("leaves a stored token as it was", async () => {
    const server = await work();
    server.set("/auth/me/sessions", { sessions: [] });
    localStorage.setItem("og-token", "ogp_mine");
    server.set("POST /auth/login", lost);
    await inOtherTab(() => password(b));
    expect(localStorage.getItem("og-token")).toBe("ogp_mine");
  });

  it("stays stopped when the sign-in was taken and only the read of who it was got lost", async () => {
    const server = await work();
    server.set("POST /auth/login", () => reply(null, 204));
    server.set("/auth/me", lost);
    await inOtherTab(() => password(b));
    await box();
    await polled(server);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(localStorage.getItem("og-user")).toBe("");
  });

  it("stays stopped when its own session had already ended", async () => {
    const server = await work();
    session = null;
    await box();
    server.set("POST /auth/login", lost);
    await inOtherTab(() => password(b));
    await box();
    await polled(server);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("stays stopped when somebody signs out while the sign-in is out", async () => {
    const server = await work();
    let fail!: () => void;
    server.set("POST /auth/login", () => new Promise((_r, no) => (fail = () => no(new TypeError("Failed to fetch")))));
    const set = vi.fn();
    await inOtherTab(async () => {
      const out = password(b).catch(set);
      await waitFor(() => expect(fail).toBeDefined());
      bGate.signedOut();
      fail();
      await out;
    });
    await box();
    await polled(server);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(localStorage.getItem("og-user")).toBe("");
  });
});

describe("what the other tabs are told", () => {
  const told = () => localStorage.getItem("og-user");

  it("is that nobody is known, from before a sign-in goes out until who it is has been read", async () => {
    const during: (string | null)[] = [];
    let answer: (() => void) | undefined;
    await work({
      "POST /auth/login": () => {
        during.push(told());
        session = ann;
        return reply(null, 204);
      },
      "/auth/me": () => (session ? (during.length ? new Promise((r) => (answer = () => r(ann))) : ann) : refusal()),
    });
    expect(told()).toBe("u-ann");
    session = null;
    await signIn("ann");
    await waitFor(() => expect(answer).toBeDefined());
    expect(during).toEqual([""]);
    expect(told()).toBe("");
    answer!();
    await waitFor(() => expect(told()).toBe("u-ann"));
  });

  it("stays that when the sign-in was taken and the read of who it was is lost", async () => {
    let lost = false;
    await work({ "/auth/me": () => (lost ? Promise.reject(new TypeError("Failed to fetch")) : signedIn(() => session)({ body: null })) });
    session = null;
    const b = within(await box());
    lost = true;
    await signIn("bob");
    expect(await b.findByRole("alert")).toHaveTextContent("could not be reached");
    expect(told()).toBe("");
  });

  it("is put back when the sign-in is refused", async () => {
    await work();
    session = null;
    const b = within(await box());
    await signIn("ann", "wrong");
    expect(await b.findByRole("alert")).toHaveTextContent("Invalid username or password.");
    expect(told()).toBe("u-ann");
  });
});

describe("signing out", () => {
  const Railed = () => (
    <>
      <Sidebar collapsed={false} onToggle={() => {}} />
      <Work />
    </>
  );
  async function railed(table: Table = {}) {
    const server = open({ "/simulation": { outposts: [] }, ...table }, Railed);
    await screen.findByLabelText("Name");
    type("Name", "Acme");
    return server;
  }
  const signOut = () => fireEvent.click(screen.getByRole("button", { name: "Sign out" }));

  it("tells the other tabs", async () => {
    await railed();
    expect(localStorage.getItem("og-user")).toBe("u-ann");
    signOut();
    await waitFor(() => expect(localStorage.getItem("og-user")).toBe(""));
  });

  it("goes to the sign-in page with no box, though the page's reads are refused", async () => {
    const server = await railed();
    signOut();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
    await polled(server);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(window.location.pathname).toBe("/login");
  });

  it("takes a session the server says is over as signed out", async () => {
    await railed({ "POST /auth/logout": () => ((session = null), refusal()) });
    signOut();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
  });

  it.each([
    ["there is no answer", () => Promise.reject(new TypeError("Failed to fetch"))],
    ["the server fails", () => reply({ status: 500 }, 500)],
    ["something else answers", () => new Response("<html>")],
  ])("reports when it did not finish: %s", async (_n, answer) => {
    const server = await railed({ "POST /auth/logout": answer });
    signOut();
    const said = await screen.findByTestId("toast");
    expect(said).toHaveTextContent("Sign-out did not finish");
    expect(said).toHaveTextContent("You may still be signed in. Try again.");
    expect(window.location.pathname).toBe("/vendors");
    expect(screen.getByLabelText("Name")).toHaveValue("Acme");
    server.set("POST /auth/logout", () => ((session = null), reply(null, 204)));
    signOut();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
  });

  it("goes to the sign-in page when a sign-out it could not confirm turns out to have landed", async () => {
    await railed({
      "POST /auth/logout": () => {
        session = null;
        return Promise.reject(new TypeError("Failed to fetch"));
      },
    });
    signOut();
    expect(await screen.findByText("Sign in to the operator console.")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("opens the box again for a session that ends long after a sign-out that never landed", async () => {
    const server = await railed({ "POST /auth/logout": () => Promise.reject(new TypeError("Failed to fetch")) });
    signOut();
    await screen.findByTestId("toast");
    const before = server.callsTo("GET", "/healthz").length;
    await waitFor(() => expect(server.callsTo("GET", "/healthz").length).toBeGreaterThan(before + 1));
    session = null;
    expect(await box()).toBeInTheDocument();
  });

  it("starts the page fresh when somebody else signs in after it", async () => {
    window.history.pushState({}, "", "/vendors");
    await railed();
    signOut();
    await screen.findByText("Sign in to the operator console.");
    await waitFor(() => expect(window.location.search).toBe(""));
    type("Username", "bob");
    type("Password", "right");
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    await waitFor(() => expect(fresh).toHaveBeenCalledWith("/"));
  });

  it("reports on the forced password page too", async () => {
    session = { ...ann, person: { username: "ann", must_change_password: true } };
    open({ "POST /auth/logout": () => Promise.reject(new TypeError("Failed to fetch")) }, ForceChangePassword);
    fireEvent.click(await screen.findByText("Sign out"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign-out did not finish. You may still be signed in. Try again.");
  });
});

// A toast is drawn in the body, beside the app: the box must cover it as well.
it("covers a toast already up", async () => {
  await work();
  toast.success("Saved");
  await screen.findByTestId("toast");
  session = null;
  await box();
  expect(screen.getByTestId("toast").closest("[inert]")).not.toBeNull();
});

// The sign-in page is a sign-in form itself, so the box never opens over it
// (#4436). This tab still knows who it was when the next sign-in fails.
describe("a sign-in that fails on the sign-in page", () => {
  it("leaves one sign-in form on screen", async () => {
    window.history.pushState({}, "", "/login");
    const server = open();
    await screen.findByRole("button", { name: "Sign in" });
    await server.settle();
    session = null;
    type("Username", "ann");
    type("Password", "wrong");
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Invalid username or password.");
    await vi.advanceTimersByTimeAsync(60_000);
    await comeBack(server);
    expect(server.callsTo("GET", "/auth/me").length).toBeGreaterThan(1);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getAllByLabelText("Username")).toHaveLength(1);
    // And the form on the page still signs them in.
    type("Password", "right");
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    await waitFor(() => expect(window.location.pathname).toBe("/"));
  });
});

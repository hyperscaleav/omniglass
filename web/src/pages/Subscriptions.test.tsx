import { revalidate as refetch } from "@solidjs/router";
import { describe, it, expect, afterEach, vi } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import Subscriptions from "./Subscriptions";
import { pageHeader } from "../lib/handover";
import { type Me } from "../lib/auth";
import { type RuleMatch, type Subscription } from "../lib/subscriptions";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { answerConfirms } from "../lib/confirm.testkit";

// My alarm subscriptions (#1355). The fake server answers the list, the writes,
// the :test preview and the expression check a test drives, and refuses
// anything else.
const viewer: Me = { user: { id: "u-1", kind: "person" }, person: { username: "ada", email: "ada@example.com" }, permissions: ["*:read", "notification:subscribe"], grants: [] };
const noSubscribe: Me = { user: { id: "u-2", kind: "person" }, person: { username: "bo" }, permissions: ["*:read"], grants: [] };

const outages: Subscription = {
  id: "r-1", name: "hq-outages", label: "HQ outages", on: ["raised", "cleared"], when: "severity_rank >= 40",
  channels: ["inbox", "email"], enabled: true, created_at: "2026-10-01T00:00:00Z", updated_at: "2026-10-01T00:00:00Z",
} as Subscription;
const everything: Subscription = {
  id: "r-2", name: "everything", on: ["raised"], when: "", channels: ["inbox"], enabled: false,
  created_at: "2026-10-01T00:00:00Z", updated_at: "2026-10-01T00:00:00Z",
} as Subscription;

const validated = (ok = true) => ({ ok, site: "action", value_type: "bool", result_type: "bool", diagnostics: [], bindings: [{ name: "severity_rank", type: "int", doc: "The severity's rank" }], builtins: ["len"], budget: { iterations: 1, memory: 1, deadline: "5ms" } });

// routes say what each test drives beyond the list: the writes and the preview.
async function mount(opts: { me?: Me; rules?: Subscription[]; routes?: Table } = {}) {
  const me = opts.me ?? viewer;
  const server = serve({
    "/auth/me": me,
    "/severity-levels": { severity_levels: [] },
    "/auth/me/action-rules": { action_rules: opts.rules ?? [] },
    "POST /expressions:validate": validated(),
    ...opts.routes,
  });
  window.history.pushState({}, "", "/profile/subscriptions");
  renderRoutes([
    { path: "/profile/subscriptions", component: () => <SignedIn><Subscriptions /></SignedIn> },
    { path: "/profile", component: () => <div data-testid="profile-page" /> },
  ]);
  await server.settle();
  return { server };
}

describe("Subscriptions", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    window.history.pushState({}, "", "/");
  });

  it("lists each subscription: name, transitions, when, channels and status", async () => {
    await mount({ rules: [outages, everything] });
    const rows = await screen.findAllByTestId("sub-row");
    expect(rows).toHaveLength(2);
    const [a, b] = rows;
    expect(within(a).getByText("HQ outages")).toBeTruthy();
    expect(within(a).getByText("hq-outages")).toBeTruthy();
    expect(within(a).getByText("raised")).toBeTruthy();
    expect(within(a).getByText("cleared")).toBeTruthy();
    expect(within(a).getByText("severity_rank >= 40")).toBeTruthy();
    expect(within(a).getByText("email")).toBeTruthy();
    expect(within(a).getByTestId("sub-status").textContent).toBe("active");
    expect(within(b).getByText("every alarm you can see")).toBeTruthy();
    expect(within(b).getByTestId("sub-status").textContent).toBe("paused");
    expect(within(b).getByRole("button", { name: "Resume everything" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "New subscription" })).toBeTruthy();
  });

  it("teaches the empty page and offers the create", async () => {
    await mount({ rules: [] });
    const empty = await screen.findByTestId("subs-empty");
    fireEvent.click(within(empty).getByRole("button", { name: "New subscription" }));
    expect(await screen.findByRole("dialog")).toBeTruthy();
  });

  it("pauses an active subscription", async () => {
    let paused = false;
    const { server } = await mount({
      rules: [outages, everything],
      routes: {
        "/auth/me/action-rules": () => ({ action_rules: [{ ...outages, enabled: !paused }, everything] }),
        "PATCH /auth/me/action-rules/{name}": () => {
          paused = true;
          return { ...outages, enabled: false };
        },
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Pause HQ outages" }));
    await waitFor(() => expect(server.callsTo("PATCH", "/auth/me/action-rules/hq-outages").map((c) => c.body)).toEqual([{ enabled: false }]));
    await waitFor(() => expect(within(screen.getAllByTestId("sub-row")[0]).getByTestId("sub-status").textContent).toBe("paused"));
  });

  it("deletes after a confirm, and not without one", async () => {
    let gone = false;
    const { server } = await mount({
      routes: {
        "/auth/me/action-rules": () => ({ action_rules: gone ? [outages] : [outages, everything] }),
        "DELETE /auth/me/action-rules/{name}": () => {
          gone = true;
          return reply(null, 204);
        },
      },
    });
    const deleted = () => server.callsTo("DELETE", "/auth/me/action-rules/everything").length;
    const ask = answerConfirms(false, true);
    const del = await screen.findByRole("button", { name: "Delete everything" });
    fireEvent.click(del);
    expect(ask).toHaveBeenCalledTimes(1);
    expect(deleted()).toBe(0);
    fireEvent.click(del);
    await waitFor(() => expect(deleted()).toBe(1));
    await waitFor(() => expect(screen.getAllByTestId("sub-row")).toHaveLength(1));
  });

  it("tests the draft against my recent alarms and renders each verdict", async () => {
    const matches: RuleMatch[] = [
      { alarm: "a-1", component: "hq-boardroom-dsp", severity: "high", message: "DSP not answering", transition: "raised", at: new Date().toISOString(), matched: true },
      { alarm: "a-2", component: "hq-lobby-display", severity: "info", message: "Input lost", transition: "raised", at: new Date().toISOString(), matched: false },
      { alarm: "a-3", component: "hq-mic-1", severity: "high", message: "Battery low", transition: "raised", at: new Date().toISOString(), matched: false, error: "the when did not run: division by zero" },
    ] as RuleMatch[];
    const { server } = await mount({ rules: [outages], routes: { "POST /auth/me/action-rules:testDraft": { matches } } });
    const sent = () => server.callsTo("POST", "/auth/me/action-rules:testDraft")[0]?.body;
    fireEvent.click(await screen.findByRole("button", { name: "Edit HQ outages" }));
    const dialog = await screen.findByRole("dialog");
    // Drop the cleared transition from the draft, then test: the draft is what is judged.
    fireEvent.change(within(dialog).getByRole("checkbox", { name: "cleared" }));
    const test = within(dialog).getByTestId("sub-test");
    await waitFor(() => expect((within(test).getByRole("button", { name: "Test" }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(within(test).getByRole("button", { name: "Test" }));
    await waitFor(() => expect(within(test).getAllByTestId("sub-test-match")).toHaveLength(3));
    expect(sent()).toEqual({ on: ["raised"], when: "severity_rank >= 40", limit: 20 });
    expect(within(test).getByTestId("sub-test-summary").textContent).toContain("1 of 3 would have told you");
    expect(within(test).getByText("1 could not be judged")).toBeTruthy();
    const verdicts = within(test).getAllByTestId("sub-test-match").map((m) => m.dataset.verdict);
    expect(verdicts).toEqual(["matched", "missed", "error"]);
    expect(within(test).getByText("the when did not run: division by zero")).toBeTruthy();
    // Changing the draft marks the verdicts stale until the next run.
    fireEvent.change(within(dialog).getByRole("checkbox", { name: "cleared" }));
    expect(await within(test).findByText("stale")).toBeTruthy();
  });

  it("tests a new draft with no saved subscription at all", async () => {
    const { server } = await mount({
      rules: [],
      routes: {
        "POST /auth/me/action-rules:testDraft": { matches: [{ alarm: "a-1", component: "hq-boardroom-dsp", severity: "high", message: "DSP not answering", transition: "raised", at: new Date().toISOString(), matched: true }] },
      },
    });
    const sent = () => server.callsTo("POST", "/auth/me/action-rules:testDraft")[0]?.body;
    fireEvent.click(within(await screen.findByTestId("subs-empty")).getByRole("button", { name: "New subscription" }));
    const test = within(await screen.findByRole("dialog")).getByTestId("sub-test");
    const run = within(test).getByRole("button", { name: "Test" }) as HTMLButtonElement;
    expect(run.disabled).toBe(false);
    fireEvent.click(run);
    await waitFor(() => expect(within(test).getAllByTestId("sub-test-match")).toHaveLength(1));
    expect(sent()).toEqual({ on: ["raised"], when: "", limit: 20 });
    expect(within(test).getByTestId("sub-test-summary").textContent).toContain("1 of 1 would have told you");
  });

  it("creates a subscription from the drawer", async () => {
    let made = false;
    const { server } = await mount({
      routes: {
        "/auth/me/action-rules": () => ({ action_rules: made ? [outages] : [] }),
        "POST /auth/me/action-rules": () => {
          made = true;
          return reply({ ...everything, name: "lobby", label: "Lobby", enabled: true }, 201);
        },
      },
    });
    const created = () => server.callsTo("POST", "/auth/me/action-rules")[0]?.body;
    fireEvent.click(within(await screen.findByTestId("subs-empty")).getByRole("button", { name: "New subscription" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.input(within(dialog).getByLabelText("Label"), { target: { value: "Lobby" } });
    expect((within(dialog).getByLabelText("Name") as HTMLInputElement).value).toBe("lobby");
    const submit = within(dialog).getByRole("button", { name: "Subscribe" }) as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(created()).toEqual({ name: "lobby", label: "Lobby", on: ["raised"], channels: ["inbox"], enabled: true }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("puts a refused when back under the field", async () => {
    await mount({
      rules: [outages],
      routes: {
        "PATCH /auth/me/action-rules/{name}": () =>
          reply({ status: 422, detail: "when: unknown name", errors: [{ location: "body.when", message: "unknown name sevrity", value: { line: 1, column: 1 } }] }, 422),
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Edit HQ outages" }));
    const dialog = await screen.findByRole("dialog");
    const save = within(dialog).getByRole("button", { name: "Save" }) as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(false));
    // A save sends only what changed (#4182), so there must be a change to refuse.
    fireEvent.input(within(dialog).getByLabelText("Label"), { target: { value: "HQ outages now" } });
    fireEvent.click(save);
    expect((await within(dialog).findByTestId("when-refused")).textContent).toBe("Line 1, column 1: unknown name sevrity");
  });

  it("offers no write, and asks nothing, without notification:subscribe", async () => {
    const { server } = await mount({ me: noSubscribe });
    expect(await screen.findByTestId("subs-denied")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "New subscription" })).toBeNull();
    expect(screen.queryByTestId("subs-list")).toBeNull();
    await server.settle();
    expect(server.calls.filter((c) => c.path !== "/auth/me")).toEqual([]);
  });

  it("alerts on a failed read and retries", async () => {
    let calls = 0;
    await mount({
      routes: {
        "/auth/me/action-rules": () => {
          calls++;
          return calls === 1 ? reply({ status: 500, detail: "the database is away" }, 500) : { action_rules: [outages] };
        },
      },
    });
    const alert = await screen.findByTestId("subs-error");
    expect(alert.textContent).toContain("the database is away");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findAllByTestId("sub-row")).toHaveLength(1);
  });

  it("hands the top bar a trail leading back to the profile", async () => {
    await mount({ rules: [] });
    await screen.findByTestId("subs-denied").catch(() => null);
    expect(pageHeader()?.trail).toEqual([{ key: "profile", label: "Profile", href: "/profile" }]);
  });
});

describe("saving a subscription (#4182)", () => {
  it("leaves what someone else changed", async () => {
    const { server } = await mount({ rules: [outages], routes: { "PATCH /auth/me/action-rules/{name}": outages } });
    fireEvent.click(await screen.findByRole("button", { name: "Edit HQ outages" }));
    const dialog = await screen.findByRole("dialog");
    server.set("/auth/me/action-rules", { action_rules: [{ ...outages, enabled: !outages.enabled }] });
    refetch();
    await server.settle();
    fireEvent.input(within(dialog).getByLabelText("Label"), { target: { value: "Mine" } });
    const save = within(dialog).getByRole("button", { name: "Save" }) as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(false));
    fireEvent.click(save);
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ label: "Mine" }]);
  });
});

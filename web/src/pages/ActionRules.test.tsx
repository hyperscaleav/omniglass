import { revalidate as refetch } from "@solidjs/router";
import { uuidFor } from "../lib/testids";
import { describe, it, expect, afterEach } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import ActionRules from "./ActionRules";
import { type Me } from "../lib/auth";
import { type ActionRule, type Notification } from "../lib/action_rules";
import { type NotificationTarget } from "../lib/notification_targets";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// Platform action rules (#1346): a FlatList over /action-rules. The blade
// switches a rule on and off and lists what it recently sent (picked from the
// newest notifications, a personal subscription's same-named rows left out);
// the form writes the when in the expression editor, whose check gates the
// save. The fake server answers the lists, the writes and the expression check, and
// refuses anything else.
const at = "2026-10-29T00:00:00Z";
const admin: Me = { user: { id: uuidFor("u-root"), kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: uuidFor("u-view"), kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };

const pageOps: ActionRule = {
  id: uuidFor("r-1"), name: "page-ops", label: "Page ops", on: ["raised", "cleared"], when: "severity_rank >= 40", targets: ["ops-chat"],
  namespace: "local", official: false, opt_out_allowed: false, enabled: true, created_at: at, updated_at: at,
};
const quiet: ActionRule = {
  id: uuidFor("r-2"), name: "everything", on: ["raised"], targets: ["ops-mailbox"], namespace: "local", official: false, opt_out_allowed: true, enabled: false,
  created_at: at, updated_at: at,
};
// The shipped rule (#1987): official, so its enabled switch is the only part an operator edits here.
const shipped: ActionRule = {
  id: uuidFor("r-3"), name: "platform-alarms-to-admins", label: "Platform alarms to admins", on: ["raised", "cleared"], when: "platform",
  targets: ["platform-admins", "platform-owners"], namespace: "builtin", official: true, opt_out_allowed: false, enabled: true, created_at: at, updated_at: at,
};
const target = (name: string): NotificationTarget => ({ id: uuidFor(name), name, kind: "webhook", auth: "none", official: false, enabled: true, created_at: at, updated_at: at });
const note = (over: Partial<Notification>): Notification => ({
  id: uuidFor("n"), alarm: "a", attempts: 1, channel: "webhook", component: "display-1", component_id: "c-1", created_at: at,
  notification_type: "alarm-raised", status: "sent", subject: "s", target: "ops-chat", text: "t", transition: "raised", action_rule: "page-ops",
  ...over,
});

const validated = (ok = true) => ({ ok, site: "action", value_type: "bool", result_type: "bool", diagnostics: [], bindings: [{ name: "severity_rank", type: "int", doc: "The severity's rank" }], builtins: ["len"], budget: { iterations: 1, memory: 1, deadline: "5ms" } });

// over adds or replaces routes: what a write answers, or the list after it.
// The server the last mount started; a blade's own reads land after it opens.
let current!: ReturnType<typeof serve>;

async function mount(me: Me = admin, recent: Notification[] = [], over: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "/action-rules": { action_rules: [pageOps, quiet, shipped] },
    "/notification-targets": { notification_targets: [target("ops-chat"), target("ops-mailbox")] },
    "/notification-types": { notification_types: [{ id: uuidFor("ty"), name: "alarm-raised", official: true, subject: "", text: "", created_at: at, updated_at: at }] },
    "/notifications": { notifications: recent },
    "POST /expressions:validate": () => validated(),
    ...over,
  });
  current = server;
  window.history.pushState({}, "", "/action-rules");
  renderRoutes([
    { path: "/action-rules", component: () => <SignedIn><ActionRules /></SignedIn> },
  ]);
  await server.settle();
  return server;
}

async function openBlade(label: string): Promise<HTMLElement> {
  fireEvent.click(screen.getByText(label));
  const blade = await waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return blade;
}

describe("ActionRules", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  it("lists each rule: its transitions, its when, where it sends and its status", async () => {
    await mount();
    expect(screen.getByText("Page ops")).toBeTruthy();
    expect(screen.getByText("severity_rank >= 40")).toBeTruthy();
    expect(screen.getByText("every alarm")).toBeTruthy();
    expect(screen.getByText("ops-mailbox")).toBeTruthy();
    expect(screen.getByText("disabled")).toBeTruthy();
  });

  it("offers New action rule to a writer and hides it from a viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New action rule")).toBeNull();
  });

  it("shows what the rule recently sent, leaving out a personal subscription's same-named rows", async () => {
    await mount(admin, [
      note({ id: "1", component: "display-1", status: "sent" }),
      note({ id: "2", component: "dsp-1", target: "", channel: "inbox" }),
      note({ id: "3", component: "mic-1", action_rule: "everything", target: "ops-mailbox" }),
    ]);
    const blade = await openBlade("Page ops");
    const rows = within(blade).getAllByTestId("recent-notification");
    expect(rows).toHaveLength(1);
    expect(rows[0].textContent).toContain("display-1");
    expect(rows[0].textContent).toContain("ops-chat");
  });

  it("says when a rule has sent nothing yet", async () => {
    await mount();
    const blade = await openBlade("Page ops");
    expect(within(blade).getByText("Nothing sent yet.")).toBeTruthy();
  });

  it("switches a rule back on from its blade footer", async () => {
    let on = false;
    const server = await mount(admin, [], {
      "PATCH /action-rules/local/everything": () => {
        on = true;
        return { ...quiet, enabled: true };
      },
      "/action-rules": () => ({ action_rules: [pageOps, { ...quiet, enabled: on }, shipped] }),
    });
    const blade = await openBlade("everything");
    fireEvent.click(within(blade).getByText("Enable"));
    await waitFor(() => expect(server.callsTo("PATCH", "/action-rules/local/everything")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/action-rules/local/everything")[0].body).toEqual({ enabled: true });
  });

  it("disables the shipped rule from its blade footer, its edit greyed and no delete (#1987)", async () => {
    let on = true;
    const server = await mount(admin, [], {
      "PATCH /action-rules/builtin/platform-alarms-to-admins": () => {
        on = false;
        return { ...shipped, enabled: false };
      },
      "/action-rules": () => ({ action_rules: [pageOps, quiet, { ...shipped, enabled: on }] }),
    });
    const blade = await openBlade("Platform alarms to admins");
    expect(within(blade).queryByLabelText("More actions")).toBeNull();
    expect((within(blade).getByText("Edit").closest("button") as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(within(blade).getByText("Disable"));
    await waitFor(() => expect(server.callsTo("PATCH", "/action-rules/builtin/platform-alarms-to-admins")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/action-rules/builtin/platform-alarms-to-admins")[0].body).toEqual({ enabled: false });
  });

  it("keeps the shipped rule wholly locked to a reader", async () => {
    await mount(viewer);
    const blade = await openBlade("Platform alarms to admins");
    expect(within(blade).queryByText("Disable")).toBeNull();
  });

  it("creates a rule once its when compiles, sending the targets picked", async () => {
    const server = await mount(admin, [], {
      "POST /action-rules": { ...pageOps, name: "page-night", label: "Page night" },
      "/action-rules": { action_rules: [pageOps, quiet] },
    });
    fireEvent.click(screen.getByText("New action rule"));
    await screen.findByPlaceholderText("Page ops");
    await current.settle();
    fireEvent.input(await screen.findByPlaceholderText("Page ops"), { target: { value: "Page night" } });
    const group = screen.getByRole("group", { name: "Send to" });
    fireEvent.click(within(group).getByLabelText("ops-chat"));
    const submit = screen.getByRole("button", { name: /Create action rule/ });
    await waitFor(() => expect((submit as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(server.callsTo("POST", "/action-rules")).toHaveLength(1));
    expect(server.callsTo("POST", "/action-rules")[0].body).toEqual({ name: "page-night", label: "Page night", on: ["raised"], targets: ["ops-chat"], enabled: true, opt_out_allowed: false });
  });

  it("opens a fresh form with nothing in red", async () => {
    await mount();
    fireEvent.click(screen.getByText("New action rule"));
    await screen.findByPlaceholderText("page-ops");
    expect(screen.queryByText("Pick at least one target to send to.")).toBeNull();
  });

  it("holds the save until a target is picked", async () => {
    await mount();
    fireEvent.click(screen.getByText("New action rule"));
    fireEvent.input(await screen.findByPlaceholderText("page-ops"), { target: { value: "page-night" } });
    expect((screen.getByRole("button", { name: /Create action rule/ }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("Pick at least one target to send to.")).toBeTruthy();
  });

  it("places a refusal of the when beside the editor", async () => {
    await mount(admin, [], {
      "PATCH /action-rules/local/page-ops": () => reply({ status: 422, detail: "when: bad", errors: [{ location: "body.when", message: "unknown name sevrity", value: { line: 1, column: 1 } }] }, 422),
    });
    const blade = await openBlade("Page ops");
    fireEvent.click(within(blade).getByText("Edit"));
    const label = await screen.findByPlaceholderText("Page ops");
    fireEvent.input(label, { target: { value: "Page ops now" } });
    const save = screen.getByRole("button", { name: /Save action rule/ });
    await waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(save);
    expect((await screen.findByTestId("action-rule-when-refused")).textContent).toBe("Line 1, column 1: unknown name sevrity");
  });
});

describe("saving an action rule (#4182)", () => {
  async function editing() {
    const server = await mount(admin, [], { "PATCH /action-rules/local/page-ops": pageOps });
    fireEvent.click(within(await openBlade("Page ops")).getByText("Edit"));
    const label = await screen.findByPlaceholderText("Page ops");
    const save = async () => {
      const button = screen.getByRole("button", { name: /Save action rule/ }) as HTMLButtonElement;
      await waitFor(() => expect(button.disabled).toBe(false));
      fireEvent.click(button);
      await server.settle();
    };
    const sent = () => server.calls.filter((c) => c.method === "PATCH").map((c) => c.body);
    return { server, label, save, sent };
  }

  it("sends nothing when nothing changed", async () => {
    const f = await editing();
    await f.save();
    expect(f.sent()).toEqual([]);
  });

  it("leaves what someone else changed", async () => {
    const f = await editing();
    f.server.set("/action-rules", { action_rules: [{ ...pageOps, enabled: false, opt_out_allowed: true }, quiet, shipped] });
    refetch();
    await f.server.settle();
    fireEvent.input(f.label, { target: { value: "Mine" } });
    await f.save();
    expect(f.sent()).toEqual([{ label: "Mine" }]);
  });
});

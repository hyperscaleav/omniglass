import { uuidFor } from "../lib/testids";
import { describe, it, expect, afterEach } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import NotificationTargets from "./NotificationTargets";
import { type Me } from "../lib/auth";
import { type NotificationTarget } from "../lib/notification_targets";
import { type ActionRule, type Notification } from "../lib/action_rules";
import { type Secret } from "../lib/secrets";
import { reply, serve, type Table, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// Notification targets (#1346): a FlatList over /notification-targets, admin
// only. The blade reveals a webhook's URL (one audited call per click), tests
// a webhook or mailbox and shows what the receiver answered, names the rules
// sending here, and lists what was recently sent. The fake server answers the list
// and its neighbours, and the writes a test drives; it refuses anything else.
const at = "2026-10-29T00:00:00Z";
const admin: Me = { user: { id: uuidFor("u-root"), kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
// Reads targets, may change nothing: a grant that carries only the read.
const reader: Me = { user: { id: uuidFor("u-r"), kind: "person" }, person: { username: "auditor" }, permissions: ["notification_target:read"], fleet_permissions: ["notification_target:read"], grants: [] };

const opsChat: NotificationTarget = {
  id: uuidFor("t-1"), name: "ops-chat", label: "Ops chat", kind: "webhook", url: "https://chat.example.com/…", auth: "hmac",
  secret: "ops-chat-signing", official: false, enabled: true, created_at: at, updated_at: at,
};
const onCall: NotificationTarget = {
  id: uuidFor("t-2"), name: "on-call-page", label: "On-call page", kind: "user_group", auth: "none", user_group: "on-call",
  channels: ["inbox", "email"], official: false, enabled: false, created_at: at, updated_at: at,
};
// The shipped target (#1987): whoever holds admin.
const admins: NotificationTarget = {
  id: uuidFor("t-3"), name: "platform-admins", label: "Platform admins", kind: "role", auth: "none", role: "admin", role_id: uuidFor("ro-1"),
  channels: ["inbox"], official: true, enabled: true, created_at: at, updated_at: at,
};
const pageOps: ActionRule = {
  id: uuidFor("r-1"), name: "page-ops", label: "Page ops", on: ["raised"], when: "", targets: ["ops-chat"], namespace: "local", official: false,
  opt_out_allowed: false, enabled: true, created_at: at, updated_at: at,
};
const sent: Notification = {
  id: uuidFor("n-1"), alarm: "a-1", attempts: 1, channel: "webhook", component: "display-1", component_id: "c-1", created_at: at,
  notification_type: "alarm-raised", status: "failed", last_error: "the receiver answered 503", subject: "s", target: "ops-chat",
  text: "t", transition: "raised", action_rule: "page-ops",
};
const signing = { id: uuidFor("s-1"), name: "ops-chat-signing", secret_type: "hmac-key", owner_kind: "platform", fields: [] } as Secret;

// over adds or replaces routes: what a write answers, or the list after it.
// The server the last mount started; a blade's own reads land after it opens.
let current!: ReturnType<typeof serve>;

async function mount(me: Me = admin, over: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "/notification-targets": { notification_targets: [opsChat, onCall, admins] },
    "/action-rules": { action_rules: [pageOps] },
    "/notifications": (req: Req) => ({ notifications: req.query.get("target") === "ops-chat" ? [sent] : [] }),
    "/secrets": { secrets: [signing] },
    "/user-groups": { groups: [{ id: uuidFor("g-1"), name: "on-call", label: "On call" }] },
    ...over,
  });
  current = server;
  window.history.pushState({}, "", "/notification-targets");
  renderRoutes([
    { path: "/notification-targets", component: () => <SignedIn><NotificationTargets /></SignedIn> },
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

describe("NotificationTargets", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  it("lists each target with its kind, where it sends and its status", async () => {
    await mount();
    expect(screen.getByText("Ops chat")).toBeTruthy();
    expect(screen.getByText("https://chat.example.com/…")).toBeTruthy();
    expect(screen.getByText("User group")).toBeTruthy();
    expect(screen.getAllByText("enabled")).toHaveLength(2);
    expect(screen.getByText("disabled")).toBeTruthy();
  });

  it("offers New target only to a caller who may create one", async () => {
    await mount(reader);
    expect(screen.queryByText("New target")).toBeNull();
  });

  it("reveals the whole URL with one audited call, and hides it again", async () => {
    const server = await mount(admin, { "POST /notification-targets/ops-chat:reveal": { name: "ops-chat", url: "https://chat.example.com/hooks/ops?token=abc" } });
    const blade = await openBlade("Ops chat");
    expect(within(blade).getByTestId("target-url").textContent).toBe("https://chat.example.com/…");
    expect(server.calls.filter((c) => c.method === "POST")).toEqual([]);
    fireEvent.click(within(blade).getByText("Reveal"));
    await waitFor(() => expect(within(blade).getByTestId("target-url").textContent).toBe("https://chat.example.com/hooks/ops?token=abc"));
    expect(server.calls.filter((c) => c.method === "POST")).toHaveLength(1);
    fireEvent.click(within(blade).getByText("Hide"));
    expect(within(blade).getByTestId("target-url").textContent).toBe("https://chat.example.com/…");
  });

  it("tests a webhook and shows what the receiver answered", async () => {
    await mount(admin, { "POST /notification-targets/ops-chat:test": { ok: false, status: 401, reason: "the receiver answered 401" } });
    const blade = await openBlade("Ops chat");
    fireEvent.click(within(blade).getByText("Send a test"));
    const result = await within(blade).findByTestId("target-test-result");
    expect(result.textContent).toBe("Not delivered: the receiver answered 401.");
    expect(result.getAttribute("data-ok")).toBe("false");
  });

  it("does not talk about saving when a test send gets no answer (#4212)", async () => {
    await mount(admin, { "POST /notification-targets/ops-chat:test": () => Promise.reject(new TypeError("Failed to fetch")) });
    const blade = await openBlade("Ops chat");
    fireEvent.click(within(blade).getByText("Send a test"));
    await waitFor(() =>
      expect(within(blade).getByRole("alert").textContent).toBe("The server could not be reached. This may or may not have been sent. Check before you try again."),
    );
  });

  it("names the rules that send here and shows what was recently sent, with a failure's reason", async () => {
    await mount();
    const blade = await openBlade("Ops chat");
    expect(within(blade).getByTestId("target-used-by").textContent).toContain("Page ops");
    const row = within(blade).getByTestId("recent-notification");
    expect(row.getAttribute("data-status")).toBe("failed");
    expect(within(row).getByTestId("recent-notification-error").textContent).toBe("the receiver answered 503");
  });

  it("offers no test for a group: people are told only about alarms", async () => {
    await mount();
    const blade = await openBlade("On-call page");
    expect(within(blade).queryByTestId("target-test")).toBeNull();
    expect(within(blade).getByText("on-call")).toBeTruthy();
  });

  it("shows a role target's role and channels, and offers no test (#1987)", async () => {
    await mount();
    expect(screen.getByText("Role")).toBeTruthy();
    const blade = await openBlade("Platform admins");
    expect(within(blade).getByTestId("target-role").textContent).toBe("admin");
    expect(within(blade).queryByTestId("target-test")).toBeNull();
  });

  it("offers a shipped target's switch and label, never its delete or its channels (#1987)", async () => {
    await mount();
    const blade = await openBlade("Platform admins");
    expect(within(blade).getByTestId("target-official").textContent).toBe("official");
    expect(within(blade).getByText("Disable")).toBeTruthy();
    expect(within(blade).queryByLabelText("More actions")).toBeNull();
    fireEvent.click(within(blade).getByText("Edit"));
    await screen.findByText("Tell them by");
    expect(screen.queryByRole("group", { name: "Tell them by" })).toBeNull();
    expect(screen.getByDisplayValue("Platform admins")).toBeTruthy();
  });

  it("offers a custom target's delete in the kebab", async () => {
    await mount();
    const blade = await openBlade("Ops chat");
    fireEvent.click(within(blade).getByLabelText("More actions"));
    expect(within(blade).getByText("Delete")).toBeTruthy();
  });

  it("disables a target from its blade footer", async () => {
    let off = false;
    const server = await mount(admin, {
      "PATCH /notification-targets/ops-chat": () => {
        off = true;
        return { ...opsChat, enabled: false };
      },
      "/notification-targets": () => ({ notification_targets: [{ ...opsChat, enabled: !off }, onCall] }),
    });
    const blade = await openBlade("Ops chat");
    fireEvent.click(within(blade).getByText("Disable"));
    await waitFor(() => expect(server.callsTo("PATCH", "/notification-targets/ops-chat")).toHaveLength(1));
    expect(server.callsTo("PATCH", "/notification-targets/ops-chat")[0].body).toEqual({ enabled: false });
  });

  it("creates a group target with only the fields a group reads", async () => {
    const server = await mount(admin, {
      "POST /notification-targets": () => reply({ ...onCall, name: "night-shift", label: "Night shift", enabled: true }, 200),
      "/notification-targets": { notification_targets: [opsChat, onCall] },
    });
    fireEvent.click(screen.getByText("New target"));
    const kind = (await screen.findByTestId("target-kind-select")) as HTMLSelectElement;
    fireEvent.change(kind, { target: { value: "user_group" } });
    await current.settle();
    fireEvent.input(screen.getByPlaceholderText("Ops chat"), { target: { value: "Night shift" } });
    const group = (await screen.findByText("Choose a user group")).closest("select") as HTMLSelectElement;
    fireEvent.change(group, { target: { value: "on-call" } });
    const submit = screen.getByRole("button", { name: /Create target/ });
    await waitFor(() => expect((submit as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(server.callsTo("POST", "/notification-targets")).toHaveLength(1));
    expect(server.callsTo("POST", "/notification-targets")[0].body).toEqual({ name: "night-shift", label: "Night shift", kind: "user_group", enabled: true, user_group: "on-call", channels: ["inbox"] });
  });

  it("opens a fresh form with nothing in red", async () => {
    await mount();
    fireEvent.click(screen.getByText("New target"));
    await screen.findByPlaceholderText("ops-chat");
    expect(screen.queryByText("A webhook needs the URL it posts to.")).toBeNull();
  });

  it("keeps the group picked across a kind switch, shown as picked (bindSelectValue)", async () => {
    await mount();
    fireEvent.click(screen.getByText("New target"));
    const kind = (await screen.findByTestId("target-kind-select")) as HTMLSelectElement;
    fireEvent.change(kind, { target: { value: "user_group" } });
    await current.settle();
    fireEvent.change(await screen.findByTestId("target-group-select"), { target: { value: "on-call" } });
    fireEvent.change(kind, { target: { value: "webhook" } });
    fireEvent.change(kind, { target: { value: "user_group" } });
    await waitFor(() => expect((screen.getByTestId("target-group-select") as HTMLSelectElement).value).toBe("on-call"));
  });

  it("refuses to create a webhook without a URL, saying why", async () => {
    await mount();
    fireEvent.click(screen.getByText("New target"));
    fireEvent.input(await screen.findByPlaceholderText("ops-chat"), { target: { value: "ops-two" } });
    expect((screen.getByRole("button", { name: /Create target/ }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("A webhook needs the URL it posts to.")).toBeTruthy();
  });
});

describe("saving a target (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const server = await mount(admin, { "PATCH /notification-targets/ops-chat": opsChat });
    fireEvent.click(within(await openBlade("Ops chat")).getByText("Edit"));
    await server.settle();
    const button = (await screen.findByRole("button", { name: /Save target/ })) as HTMLButtonElement;
    await waitFor(() => expect(button.disabled).toBe(false));
    fireEvent.click(button);
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });
});

describe("a target's senders, before the action rules are read (#4398)", () => {
  it("does not say none sends there", async () => {
    await mount(admin, { "/action-rules": () => new Promise<never>(() => {}) });
    const blade = await openBlade("Ops chat");
    const used = within(blade).getByRole("region", { name: "Used by" });
    expect(used.textContent).not.toContain("No action rule sends here");
    expect(used.textContent).toContain("Loading…");
  });
});

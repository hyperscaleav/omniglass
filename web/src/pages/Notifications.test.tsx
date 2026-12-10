import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Notifications, { componentOption } from "./Notifications";
import * as lib from "../lib/notification_types";
import { type NotificationTypeRow } from "../lib/notification_types";
import { type Component } from "../lib/components";
import { useMe, type Me } from "../lib/auth";
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { serve, type Server } from "../testing/server";
import { uuidFor } from "../lib/testids";

// The Notifications page (#618) is a FlatList over the /notification-types
// catalog; official types are read-only, an operator's are editable by a
// caller holding notification_type:update, and the blade previews a type
// against a real alarm through the server, drafts included while editing.
const at = "2026-10-28T00:00:00Z";
const seed: NotificationTypeRow[] = [
  { id: uuidFor("alarm-raised"), name: "alarm-raised", label: "Alarm raised", subject: "[{{.SeverityLabel}}] {{.ComponentLabel}}", text: "{{.Message}}", namespace: "builtin", official: true, created_at: at, updated_at: at },
  { id: uuidFor("alarm-cleared"), name: "alarm-cleared", label: "Alarm cleared", subject: "[Cleared] {{.ComponentLabel}}", text: "{{.Message}}", namespace: "builtin", official: true, created_at: at, updated_at: at },
  { id: uuidFor("page-oncall"), name: "page-oncall", label: "Page on-call", subject: "{{.Severity | upper}} {{.Component}}", text: "{{.Message}}", namespace: "local", official: false, created_at: at, updated_at: at },
];
const comps = [{ id: uuidFor("display-1"), name: "display-1", label: "Lobby display", system_count: 0 }] as Component[];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

// The app mounts a page once the caller is known (the route guard), and this
// page builds its New button from the caller when it mounts.
function Known(p: { children: JSX.Element }) {
  const me = useMe();
  return <Show when={me.data}>{p.children}</Show>;
}

let current: Server;

async function mount(me: Me = admin) {
  const server = (current = serve({ "/auth/me": me, "/notification-types": { notification_types: seed }, "/components": { components: comps }, "/action-rules": { action_rules: [] } }));
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Known><Notifications /></Known>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

async function openBlade(label: string): Promise<HTMLElement> {
  fireEvent.click(screen.getByText(label));
  const blade = await waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return blade;
}

describe("Notifications page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the notification types with their subject and origin", async () => {
    await mount();
    expect(screen.getByText("alarm-raised")).toBeTruthy();
    expect(screen.getByText("page-oncall")).toBeTruthy();
    expect(screen.getByText("{{.Severity | upper}} {{.Component}}")).toBeTruthy();
    expect(screen.getAllByText("official").length).toBe(2);
  });

  it("offers New notification type to a writer and hides it from a viewer", async () => {
    const { unmount } = await mount(admin);
    expect(screen.getByText("New notification type")).toBeTruthy();
    unmount();
    await mount(viewer);
    expect(screen.queryByText("New notification type")).toBeNull();
  });

  it("greys Edit on an official type", async () => {
    await mount(admin);
    const blade = await openBlade("Alarm raised");
    expect(within(blade).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
  });

  it("previews against a component's alarm and lists the facts a rule reads", async () => {
    const spy = vi.spyOn(lib, "previewNotificationType").mockResolvedValue({
      subject: "HIGH display-1",
      text: "no video",
      transition: "raised",
      facts: [{ name: "Component", value: "display-1" }, { name: "Location", value: "" }],
    } as lib.NotificationPreview);
    await mount(admin);
    const blade = await openBlade("Page on-call");
    const picker = within(blade).getByLabelText("Component") as HTMLSelectElement;
    fireEvent.change(picker, { target: { value: uuidFor("display-1") } });
    fireEvent.click(within(blade).getByText("Preview", { selector: "button" }));
    await waitFor(() => expect(within(blade).getByText("HIGH display-1")).toBeTruthy());
    expect(spy).toHaveBeenCalledWith({ namespace: "local", name: "page-oncall" }, { component: uuidFor("display-1"), transition: undefined });
    expect(within(blade).getByText(".Component")).toBeTruthy();
    expect(within(blade).getByText("empty")).toBeTruthy();
  });

  it("previews the draft while editing, so what it shows is what Save would store", async () => {
    const spy = vi.spyOn(lib, "previewNotificationType").mockResolvedValue({
      subject: "x", text: "y", transition: "cleared", facts: [],
    } as lib.NotificationPreview);
    await mount(admin);
    const blade = await openBlade("Page on-call");
    fireEvent.click(within(blade).getByLabelText("Edit"));
    const subject = within(blade).getByLabelText("Subject") as HTMLInputElement;
    fireEvent.input(subject, { target: { value: "{{.Transition}}" } });
    fireEvent.change(within(blade).getByLabelText("Component"), { target: { value: uuidFor("display-1") } });
    fireEvent.change(within(blade).getByLabelText("Transition"), { target: { value: "cleared" } });
    fireEvent.click(within(blade).getByText("Preview", { selector: "button" }));
    await waitFor(() => expect(spy).toHaveBeenCalled());
    expect(spy).toHaveBeenCalledWith({ namespace: "local", name: "page-oncall" }, { component: uuidFor("display-1"), transition: "cleared", subject: "{{.Transition}}", text: "{{.Message}}" });
  });
});

describe("the preview's component picker", () => {
  it("tells two components with one generated label apart by name", async () => {
    expect(componentOption({ name: "aud-dsp", label: "DSP" })).toBe("DSP (aud-dsp)");
    expect(componentOption({ name: "panel-2" })).toBe("panel-2");
  });
});

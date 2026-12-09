import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import EventTypes from "./EventTypes";
import { type EventTypeRow } from "../lib/event_types";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The Event Types page is a single FlatList over the /event-types catalog. Official
// event types are read-only; a custom event type is writable only when
// the caller holds event_type:create / event_type:update. The fake server answers
// the catalog and who is asking.
const seed: EventTypeRow[] = [
  { name: "call-started", label: "Call Started", namespace: "builtin", official: true },
  { name: "cable-unplugged", label: "Cable unplugged", namespace: "local", official: false },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

async function mount(me: Me = admin) {
  const server = serve({ "/auth/me": me, "/event-types": { event_types: seed } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <SignedIn>
        <EventTypes />
      </SignedIn>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("Event Types page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the seeded event types", async () => {
    await mount();
    expect(screen.getByText("call-started")).toBeTruthy();
    expect(screen.getByText("cable-unplugged")).toBeTruthy();
  });

  // The identity cell puts the label on the primary line and the key beneath it, in
  // one cell, which is what makes this catalog read the same as every other list.
  it("renders the label above the key in a single identity cell", async () => {
    await mount();
    const cell = screen.getByText("call-started").closest("td");
    expect(cell?.textContent).toContain("Call Started");
    expect(screen.getAllByText("Call Started")).toHaveLength(1);
  });

  // One header word everywhere, "Name", even though this table's name is dotted
  // (call-started) rather than kebab. The separate Label column goes: the cell
  // already renders the label, so the column only repeated it.
  it("keeps the Name header and drops the redundant Label column", async () => {
    await mount();
    expect(screen.getByRole("columnheader", { name: "Name" })).toBeTruthy();
    expect(screen.queryByRole("columnheader", { name: "Label" })).toBeNull();
  });

  it("shows New event type for a caller holding event_type:create", async () => {
    await mount(admin);
    expect(screen.getByText("New event type")).toBeTruthy();
  });

  it("hides New event type from a read-only viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New event type")).toBeNull();
  });
});

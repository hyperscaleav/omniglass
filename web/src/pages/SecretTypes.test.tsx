import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { READ_ONLY_KIND_LOCK } from "../lib/catalog";
import SecretTypes from "./SecretTypes";
import { type SecretType } from "../lib/secret_types";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";

// The Secret Types page is the release-owned catalog of secret shapes, read-only
// by DESIGN, not by permission: the seed upserts it authoritatively (ON
// CONFLICT DO UPDATE) so a release can correct it, and no write route exists.
// The read-only-ness must therefore hold for an owner exactly as for anyone
// else: no create affordance, no edit pencil, no destructive action. The page
// is reached only by holders of secret:read (nav + route guard gate on the
// secret resource); a viewer-floor user never mounts it, which the nav
// tests in lib/nav.test.ts prove from the other side.
const seed: SecretType[] = [
  {
    id: uuidFor("st-snmp-community"),
    name: "snmp-community",
    label: "SNMP Community",
    namespace: "builtin", official: true,
    fields: [
      { name: "community", type: "string", secret: true, origin: "operator" },
    ],
  },
  { id: uuidFor("st-basic-auth"), name: "basic-auth", label: "Basic Auth", namespace: "builtin", official: true, fields: [] },
];

const asides = () => document.querySelectorAll("aside[data-blade]");

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const operator: Me = { user: { id: "u-op", kind: "person" }, person: { username: "op" }, permissions: ["*:read", "secret:read,reveal,create,update"], grants: [] };

async function mount(me: Me = admin) {
  const server = serve({ "/auth/me": me, "/secret-types": { secret_types: seed } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <SecretTypes />
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("SecretTypes page", async () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the catalog rows with name and label in one column", async () => {
    await mount();
    expect(screen.getByText("snmp-community")).toBeTruthy();
    expect(screen.getByText("basic-auth")).toBeTruthy();
    const cell = screen.getByText("snmp-community").closest("td");
    expect(cell?.textContent).toContain("SNMP Community");
  });

  // Read-only by design: even the owner (`>`), who holds every permission that
  // exists, gets no create affordance. Nothing on this page may mint a row.
  it("offers no create affordance, even to the owner", async () => {
    await mount(admin);
    expect(screen.queryByText(/New secret type/)).toBeNull();
    expect(screen.queryByText(/New type/)).toBeNull();
  });

  it("offers no create affordance to a secret-writing operator either", async () => {
    await mount(operator);
    expect(screen.queryByText(/New secret type/)).toBeNull();
  });

  it("blade shows the declared fields and a read-only note instead of Edit / Delete, even for the owner", async () => {
    await mount(admin);
    fireEvent.click(screen.getByText("snmp-community"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // The fields list: name, scalar type, the secret marker, the origin.
    expect(within(blade).getByText("community")).toBeTruthy();
    expect(within(blade).getByText("string")).toBeTruthy();
    expect(within(blade).getByText("secret")).toBeTruthy();
    expect(within(blade).getByText("operator")).toBeTruthy();
    // The footer carries one read-only note and no button: a kind with no write
    // route draws no dead Edit or Delete (#2431). The tooltip holds the reason.
    expect(within(blade).queryByText(/seeded with the release and read-only/)).toBeNull();
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();
    const note = within(blade).getByTestId("footer-note");
    expect(note.textContent).toBe(READ_ONLY_KIND_LOCK);
    expect(note.getAttribute("aria-label")).toBe(READ_ONLY_KIND_LOCK);
  });

  it("blade renders an empty fields list with its placeholder", async () => {
    await mount();
    fireEvent.click(screen.getByText("basic-auth"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(within(blade).getByText("No fields declared.")).toBeTruthy();
  });
});

import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, within, fireEvent, waitFor } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Tags, { CreateTagForm } from "./Tags";
import Drawer from "../components/Drawer";
import { type Tag } from "../lib/tags";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The Tags page is a single FlatList over the /tags key catalog. A fake API
// server answers the reads.
//
// The identity column is the thing worth pinning here. A tag gained a label in
// #613, so the shared cell stacks the label over the key on a labelled row and
// collapses to the key alone on one without: two copies of the same string in
// one row reads as a bug, and so does a second "Label" column beside the first.
// In the order ListTags serves them: by label, the unlabelled keys last, the
// name breaking ties (`order by label nulls last, name`, #613).
const seed: Tag[] = [
  { id: uuidFor("tag-environment"), name: "environment", label: "Environment", applies_to: [], propagates: true, allowed_values: ["prod", "dev"] },
  // Named so that a NAME sort would put it first: it comes after the labelled
  // key anyway, because it carries no label.
  { id: uuidFor("tag-aaa-region"), name: "aaa-region", applies_to: [], propagates: true, allowed_values: [] },
  { id: uuidFor("tag-icmp-rtt-avg"), name: "icmp-rtt-avg", applies_to: ["component"], propagates: false, allowed_values: [] },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

async function mount(me: Me = admin, rows: Tag[] = seed, client?: QueryClient) {
  const server = serve({ "/tags": { tags: rows }, "/auth/me": me });
  const qc = client ?? new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <SignedIn><Tags /></SignedIn>
    </QueryClientProvider>
  ));
  await server.settle();
  return Object.assign(r, { server });
}

describe("Tags page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists the seeded tags", async () => {
    await mount();
    expect(screen.getByText("environment")).toBeTruthy();
    expect(screen.getByText("icmp-rtt-avg")).toBeTruthy();
  });

  // One header word everywhere. A tag's name is validated as a dotted keyspace key
  // rather than kebab, which is a validation difference and not a second concept.
  it("heads the identity column Name", async () => {
    await mount();
    const head = screen.getAllByRole("columnheader").map((th) => th.textContent?.trim());
    expect(head[0]).toContain("Name");
  });

  // One cell, two lines, no repetition: the label over the key it belongs to.
  it("renders each name exactly once, under its label where there is one", async () => {
    await mount();
    expect(screen.getAllByText("environment")).toHaveLength(1);
    expect(screen.getAllByText("icmp-rtt-avg")).toHaveLength(1);
    const row = screen.getByText("Environment").closest("tr")!;
    expect(within(row).getByText("environment")).toBeTruthy();
    expect(screen.queryByRole("columnheader", { name: /label/i })).toBeNull();
  });

  // The name renders VERBATIM on a key with no label: nothing re-cases
  // `icmp-rtt-avg` into "Icmp Rtt Avg" to fill the gap (#613).
  it("falls back to the key verbatim where a tag has no label", async () => {
    await mount();
    const row = screen.getByText("icmp-rtt-avg").closest("tr")!;
    expect(within(row).queryByText(/Icmp/)).toBeNull();
  });

  // The server's order is the order (#757). ListTags already orders by label,
  // unlabelled last, so the page renders the rows as received: a page that sorted
  // again would put "Alpha" ahead of "Zulu" here, and a second comparator is a
  // second place for the rule to drift.
  it("renders the rows in the order the server sent them, without re-sorting", async () => {
    const sent: Tag[] = [
      { id: uuidFor("tag-zulu"), name: "zulu", label: "Zulu", applies_to: [], propagates: true, allowed_values: [] },
      { id: uuidFor("tag-alpha"), name: "alpha", label: "Alpha", applies_to: [], propagates: true, allowed_values: [] },
    ];
    await mount(admin, sent);
    const cells = screen.getAllByRole("row").slice(1).map((tr) => tr.textContent ?? "");
    expect(cells[0]).toContain("Zulu");
    expect(cells[1]).toContain("Alpha");
  });

  // The server's order puts an unlabelled key below a labelled one; the page
  // keeps it there.
  it("keeps an unlabelled key below a labelled one", async () => {
    await mount();
    const cells = screen.getAllByRole("row").slice(1).map((tr) => tr.textContent ?? "");
    const labelled = cells.findIndex((c) => c.includes("Environment"));
    const unlabelled = cells.findIndex((c) => c.includes("aaa-region"));
    expect(labelled).toBeGreaterThanOrEqual(0);
    expect(unlabelled).toBeGreaterThan(labelled);
  });

  it("keeps the governance columns beside the key", async () => {
    await mount();
    const head = screen.getAllByRole("columnheader").map((th) => th.textContent?.trim());
    expect(head.some((h) => h?.includes("Applies to"))).toBe(true);
    expect(head.some((h) => h?.includes("Binding"))).toBe(true);
    const row = screen.getByText("icmp-rtt-avg").closest("tr")!;
    expect(within(row).getByText("component")).toBeTruthy();
    expect(within(row).getByText("flat")).toBeTruthy();
  });

  it("shows New tag for a caller holding tag:create", async () => {
    await mount(admin);
    expect(screen.getByText("New tag")).toBeTruthy();
  });

  it("hides New tag from a read-only viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New tag")).toBeNull();
  });
});

// Whether a key cascades is an on/off state, so it is a Switch (#2485): a
// named role=switch the form reads, on by default, off when flipped.
describe("CreateTagForm binding", () => {
  afterEach(() => vi.restoreAllMocks());

  it("posts propagates from the switch, cascading by default", async () => {
    const bodies: unknown[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input: RequestInfo | URL) => {
      const req = input as Request;
      if (req.method === "POST") bodies.push(await req.clone().json());
      return new Response(JSON.stringify({ id: uuidFor("tag-new"), name: "cost-center", applies_to: [], propagates: false, allowed_values: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(() => (
      <QueryClientProvider client={qc}>
        <Drawer open onClose={() => {}} title="New tag">
          <CreateTagForm onCreated={() => {}} initialName="cost-center" />
        </Drawer>
      </QueryClientProvider>
    ));
    const sw = screen.getByRole("switch", { name: /Cascades to descendants/ }) as HTMLInputElement;
    expect(sw.checked).toBe(true);
    fireEvent.click(sw);
    await waitFor(() => expect(sw.checked).toBe(false));
    fireEvent.click(screen.getByRole("button", { name: "Create tag" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({ name: "cost-center", propagates: false });
  });
});

// The caller's permissions can change while the page is open (the session
// refetches). The New tag button follows them (#3465).
describe("Tags page create button follows the session", () => {
  it("appears when the session gains tag:create, and goes when it is lost", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const server = (await mount(viewer, seed, qc)).server;
    expect(screen.queryByText("New tag")).toBeNull();
    server.set("/auth/me", admin);
    await qc.invalidateQueries();
    expect(await screen.findByText("New tag")).toBeTruthy();
    server.set("/auth/me", viewer);
    await qc.invalidateQueries();
    await waitFor(() => expect(screen.queryByText("New tag")).toBeNull());
  });
});

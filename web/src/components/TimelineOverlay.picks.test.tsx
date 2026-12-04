import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { Router, Route, useLocation } from "@solidjs/router";
import TimelineOverlay from "./TimelineOverlay";
import { CursorProvider, createCursor } from "../lib/cursor";
import type { TimeRange } from "../lib/time_range";

// The Properties and Metrics lanes' defaults and picks (#3061): a lane starts
// on the keys the running drivers star (#3161), Pick offers what changed in
// range as one-click quick-adds, and the picks live in the page's address.
const starred = { properties: [] as string[], metrics: [] as string[] };
// The owner's starred keys, as the page hands them to the overlay (#3161).
const starredProp = () => [...starred.properties.map((key) => ({ key, lane: "property" as const })), ...starred.metrics.map((key) => ({ key, lane: "metric" as const }))];

beforeEach(() => {
  starred.properties = [];
  starred.metrics = [];
  window.history.replaceState(null, "", "/");
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const MIN = 60_000;
const now = Date.now();
const ago = (m: number) => new Date(now - m * MIN).toISOString();
const hour: TimeRange = { kind: "preset", preset: "1h" };

function stub() {
  const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200, headers: { "content-type": "application/json" } });
  const prop = (k: string) => ({ property_type_name: k, label: k === "input" ? "Input Source" : undefined, property_type_id: k, data_type: "string", from_contract: true, is_set: false, required: false });
  const series: Record<string, unknown> = {
    // A real change: it differs from the value carried in.
    input: { entity: "disp", key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: ago(30), value: "hdmi2" }] },
    // A first observation: nothing before it, so no change.
    firmware: { entity: "disp", key: "firmware", instance: "", points: [{ ts: ago(30), value: "1.2" }] },
    // A repeat of the value held: no change.
    power: { entity: "disp", key: "power", instance: "", carried_in: "on", points: [{ ts: ago(30), value: "on" }] },
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const req = input instanceof Request ? input : new Request(String(input));
      const path = new URL(req.url).pathname.replace(/^\/api\/v1/, "");
      const body = req.method === "POST" ? await req.clone().json() : undefined;
      if (path.endsWith("/health")) return json({ health: "healthy", carried_in: "healthy", transitions: [] });
      if (path === "/auth/me") return json({ username: "dev", permissions: ["*:*"] });
      if (path === "/components/disp/properties") return json({ properties: ["input", "firmware", "power"].map(prop) });
      if (path === "/views:run") {
        const b = body!.bindings[0];
        const result = { covered_from: ago(10000), cursor: "b.1", entities: [], from: b.from, to: b.to } as Record<string, unknown>;
        if (b.primitive === "property") result.property = (b.keys ?? []).map((k: string) => series[k]).filter(Boolean);
        return json({ cursor: "b.1", now: new Date(now).toISOString(), results: [result] });
      }
      return json({ alarms: [], commands: [], properties: [], metrics: [], event_rules: [], severity_levels: [] });
    }),
  );
}

function Where() {
  const l = useLocation();
  return <output data-testid="where">{l.search}</output>;
}

function mount(host: "page" | "blade" = "page") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const cursor = createCursor();
  render(() => (
    <Router
      root={() => (
        <QueryClientProvider client={qc}>
          <CursorProvider cursor={cursor}>
            <Where />
            <TimelineOverlay starred={starredProp()} kind="components" id="disp" range={hour} host={host} />
          </CursorProvider>
        </QueryClientProvider>
      )}
    >
      <Route path="*" component={() => null} />
    </Router>
  ));
}

const header = () => screen.getByTestId("timeline-lane-properties");
const openPick = async () => {
  // Pick is live once the keys are read, and the suggestions once their changes are.
  await waitFor(() => expect((screen.getByRole("button", { name: "Pick properties" }) as HTMLButtonElement).disabled).toBe(false));
  const btn = screen.getByRole("button", { name: "Pick properties" });
  fireEvent.click(btn);
  return await screen.findByTestId("pick-suggestions", {}, { timeout: 3000 });
};

describe("the Properties lane's default", () => {
  it("starts empty without stars: its header, a count of 0 and Pick, no row", async () => {
    stub();
    mount();
    await waitFor(() => expect(header().textContent).toContain("0"));
    expect(screen.queryAllByTestId("timeline-property-row")).toHaveLength(0);
    expect(screen.getByRole("button", { name: "Pick properties" })).toBeTruthy();
  });

  it("lets a pick in the address win over the starred keys, and - empty the lane", async () => {
    starred.properties = ["power"];
    stub();
    window.history.replaceState(null, "", "/?properties=input");
    mount();
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    expect(screen.getByTestId("timeline-property-row").textContent).toContain("Input Source");
    cleanup();
    window.history.replaceState(null, "", "/?properties=-");
    mount();
    await waitFor(() => expect(screen.getByRole("button", { name: "Pick properties" })).toBeTruthy());
    expect(screen.queryAllByTestId("timeline-property-row")).toHaveLength(0);
  });

  it("shows the starred keys the owner holds, before any pick", async () => {
    starred.properties = ["power"];
    stub();
    mount();
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    expect(screen.getByTestId("timeline-property-row").textContent).toContain("power");
  });
});

describe("Pick's quick-adds", () => {
  it("lists what changed in range, a first observation and a repeat left out", async () => {
    stub();
    mount();
    const box = await openPick();
    await waitFor(() => expect(within(box).getByText("1 changed in this range")).toBeTruthy());
    const adds = within(box).getAllByRole("button", { name: /^Add (?!all)/ });
    expect(adds).toHaveLength(1);
    expect(adds[0].textContent).toContain("Input Source");
  });

  it("names a picker item by its catalog label, the raw key muted beside it", async () => {
    stub();
    mount();
    const box = await openPick();
    const add = within(box).getByRole("button", { name: "Add Input Source" });
    expect(add.textContent).toContain("Input Source");
    expect(add.textContent).toContain("input");
    const item = screen.getByText("Input Source", { selector: "label span" });
    expect(item.parentElement!.textContent).toContain("input");
  });

  it("adds one key on a click, and the lane draws it", async () => {
    stub();
    mount();
    fireEvent.click(within(await openPick()).getByRole("button", { name: "Add Input Source" }));
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    expect(screen.getByTestId("timeline-property-row").textContent).toContain("Input Source");
  });

  it("adds every changed key with Add all changed", async () => {
    stub();
    mount();
    fireEvent.click(within(await openPick()).getByRole("button", { name: "Add all changed" }));
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
  });
});

describe("picks in the address", () => {
  it("keeps a page's picks in its URL", async () => {
    stub();
    mount("page");
    fireEvent.click(within(await openPick()).getByRole("button", { name: "Add Input Source" }));
    await waitFor(() => expect(screen.getByTestId("where").textContent).toContain("properties=input"));
  });

  it("reads picks back from the URL on load", async () => {
    window.history.replaceState(null, "", "/?properties=power,input");
    stub();
    mount("page");
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(2));
  });

  it("ignores a key in the address the component does not have", async () => {
    window.history.replaceState(null, "", "/?properties=ghost,power");
    stub();
    mount("page");
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    expect(screen.getByTestId("timeline-property-row").textContent).toContain("power");
  });

  it("keeps a blade's picks to itself, the page's address untouched", async () => {
    stub();
    mount("blade");
    fireEvent.click(within(await openPick()).getByRole("button", { name: "Add Input Source" }));
    await waitFor(() => expect(screen.getAllByTestId("timeline-property-row")).toHaveLength(1));
    expect(screen.getByTestId("where").textContent).toBe("");
  });
});

import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "../testing/render";
import { serve } from "../testing/server";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";
import OutpostEndpoints, { PAGE_ROWS } from "./OutpostEndpoints";
import type { OutpostEndpoint, OutpostEndpoints as Answer } from "../lib/outpost_endpoints";

// An outpost's endpoints (#3579): problems first, then every endpoint grouped
// and searchable, read for this outpost alone and live on its topic.
freezeClock();

const FRESH_S = 150;
const up = (id: string, over: Partial<OutpostEndpoint> = {}): OutpostEndpoint => ({
  id,
  name: "icmp",
  transport: "icmp",
  task_enabled: true,
  reach: { value: "up", changed_at: ago(3_600_000) },
  last_seen_at: ago(5_000),
  ...over,
});

const huddle = { system: "huddle", system_id: "s-1", system_label: "Huddle 1" };
const room = { location: "rm-1", location_id: "l-1", location_label: "Room 1" };
const seed = (): OutpostEndpoint[] => [
  up("codec", { label: "Codec LAN", component: "codec-1", component_id: "c-1", component_label: "Codec 1", ...huddle, ...room }),
  up("display", { label: "Display LAN", component: "display-1", component_id: "c-2", component_label: "Display 1", ...huddle, ...room, reach: { value: "down", changed_at: ago(240_000) } }),
  up("switch", { label: "Closet switch", component: "switch-1", component_id: "c-3", component_label: "Switch 1", transport: "snmp", last_seen_at: ago(600_000) }),
  up("panel", { label: "Touch panel", component: "panel-1", component_id: "c-4", component_label: "Panel 1", transport: "http", task_enabled: false }),
  up("mic", { label: "Ceiling mic", component: "mic-1", component_id: "c-5", component_label: "Mic 1", reach: undefined, last_seen_at: undefined }),
];

// mount serves the outpost's endpoints from rows() (read again on each
// request) and an open stream the test can write notices into.
function mount(rows: () => OutpostEndpoint[], extra: { tickMs?: number } = {}) {
  let stream: ReadableStreamDefaultController<Uint8Array> | undefined;
  const server = serve({
    "/outposts/{name}/endpoints": (): Answer => ({ outpost: "edge-1", fresh_for_seconds: FRESH_S, endpoints: rows() }),
    "/views:watch": () => new Response(new ReadableStream<Uint8Array>({ start: (c) => (stream = c) }), { status: 200, headers: { "content-type": "text/event-stream" } }),
  });
  const onOpen = vi.fn();
  const view = render(() => <OutpostEndpoints name="edge-1" onOpen={onOpen} tickMs={extra.tickMs} />);
  const notice = async () => {
    await waitFor(() => expect(stream).toBeDefined());
    const ev = { topic: "outpost:edge-1", kind: "outpost", id: "o-1", op: "update", v: 2 };
    stream!.enqueue(new TextEncoder().encode(`id: b.2\nevent: changed\ndata: ${JSON.stringify(ev)}\n\n`));
  };
  return Object.assign(view, { server, onOpen, notice });
}

const summary = () => screen.getByTestId("endpoint-summary");
const stateButton = (state: string) => within(summary()).getAllByRole("button").find((b) => b.textContent?.replace(/^\d+/, "") === state)!;
const countOf = (state: string) => stateButton(state).textContent;
const attention = () => screen.getByTestId("needs-attention");
const rowLabels = (el: HTMLElement) => within(el).queryAllByTestId("endpoint-row").map((r) => r.textContent ?? "");

describe("OutpostEndpoints", () => {
  it("reads only its own outpost's endpoints, on its topic, and counts each state", async () => {
    const { server } = mount(seed);
    await screen.findByTestId("endpoint-summary");
    expect(server.callsTo("GET", "/outposts/edge-1/endpoints")).toHaveLength(1);
    expect(server.callsTo("GET", "/tasks")).toHaveLength(0);
    expect(server.callsTo("GET", "/endpoints")).toHaveLength(0);
    await waitFor(() => expect(server.callsTo("GET", "/views:watch")).toHaveLength(1));
    expect(new URLSearchParams(server.callsTo("GET", "/views:watch")[0].query).get("topics")).toBe("outpost:edge-1");
    expect(within(summary()).getByRole("button", { name: /5 total/ })).toBeTruthy();
    expect(countOf("responding")).toBe("1responding");
    expect(countOf("down")).toBe("1down");
    expect(countOf("stale")).toBe("1stale");
    expect(countOf("unknown")).toBe("1unknown");
    expect(countOf("disabled")).toBe("1disabled");
  });

  it("puts the down and the stale under Needs attention, by system or else component, and a row opens its component", async () => {
    const { onOpen } = mount(seed);
    await screen.findByTestId("needs-attention");
    expect(within(attention()).getByText("Huddle 1")).toBeTruthy();
    expect(within(attention()).getAllByText("Switch 1")[0].className).toContain("font-medium");
    const rows = rowLabels(attention());
    expect(rows).toHaveLength(2);
    expect(rows[0]).toContain("Display LAN");
    expect(rows[0]).toContain("down 4m ago");
    expect(rows[1]).toContain("Closet switch");
    expect(rows[1]).toContain("last heard 10m ago");
    fireEvent.click(within(attention()).getAllByTestId("endpoint-row")[0]);
    expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: "display", component_id: "c-2" }));
  });

  it("reads 'All N endpoints responding' when nothing needs attention", async () => {
    mount(() => [up("a"), up("b")]);
    expect(await within(await screen.findByTestId("needs-attention")).findByText("All 2 endpoints responding")).toBeTruthy();
  });

  it("filters the list to the state a count names, and back", async () => {
    mount(seed);
    await screen.findByTestId("endpoint-summary");
    const list = screen.getByTestId("endpoint-groups");
    // Groups start collapsed.
    expect(rowLabels(list)).toHaveLength(0);
    fireEvent.click(stateButton("down"));
    await waitFor(() => expect(rowLabels(list)).toEqual([expect.stringContaining("Display LAN")]));
    fireEvent.click(within(summary()).getByRole("button", { name: /total/ }));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(0));
  });

  it("moves an endpoint whose reachability goes down under Needs attention on a notice, with no poll", async () => {
    let rows = [up("a", { label: "Projector LAN", component: "proj-1", component_label: "Projector 1" }), up("b")];
    const { server, notice } = mount(() => rows);
    expect(await within(await screen.findByTestId("needs-attention")).findByText("All 2 endpoints responding")).toBeTruthy();
    rows = [{ ...rows[0], reach: { value: "down", changed_at: ago(0) } }, rows[1]];
    await notice();
    await waitFor(() => expect(rowLabels(attention())).toEqual([expect.stringContaining("Projector LAN")]));
    expect(server.callsTo("GET", "/outposts/edge-1/endpoints")).toHaveLength(2);
  });

  it("reconciles a refetch into the rows on screen: a row that did not change keeps its element", async () => {
    let rows = [up("a", { label: "Projector LAN" }), up("b", { label: "Camera LAN" })];
    const { notice } = mount(() => rows);
    await screen.findByTestId("endpoint-summary");
    const list = screen.getByTestId("endpoint-groups");
    fireEvent.click(within(list).getByText("No system"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(2));
    const camera = within(list).getByText("Camera LAN").closest("[data-testid=endpoint-row]");
    rows = [{ ...rows[0], label: "Projector LAN (rack)" }, { ...rows[1] }];
    await notice();
    await within(list).findByText("Projector LAN (rack)");
    expect(within(list).getByText("Camera LAN").closest("[data-testid=endpoint-row]")).toBe(camera);
  });

  it("turns an endpoint stale when its window passes, with no request", async () => {
    const { server } = mount(() => [up("a", { label: "Projector LAN", last_seen_at: ago(140_000) })], { tickMs: 20 });
    expect(await within(await screen.findByTestId("needs-attention")).findByText("All 1 endpoints responding")).toBeTruthy();
    vi.setSystemTime(FROZEN_NOW + 20_000);
    await waitFor(() => expect(countOf("stale")).toBe("1stale"));
    expect(rowLabels(attention())).toEqual([expect.stringContaining("Projector LAN")]);
    expect(server.callsTo("GET", "/outposts/edge-1/endpoints")).toHaveLength(1);
  });

  it("narrows the list as you search, keeping the old results up while it catches up", async () => {
    mount(seed);
    await screen.findByTestId("endpoint-summary");
    const list = screen.getByTestId("endpoint-groups");
    fireEvent.input(screen.getByLabelText("Search endpoints"), { target: { value: "closet" } });
    // The list never shows an empty answer on its way to the right one.
    expect(within(list).queryByText("No endpoint matches.")).toBeNull();
    await waitFor(() => expect(rowLabels(list)).toEqual([expect.stringContaining("Closet switch")]));
    fireEvent.input(screen.getByLabelText("Search endpoints"), { target: { value: "nothing like it" } });
    expect(await within(list).findByText("No endpoint matches.")).toBeTruthy();
  });

  it("keeps a group you opened open when a search narrows the list, and still lets you close one", async () => {
    mount(seed);
    await screen.findByTestId("endpoint-summary");
    const list = screen.getByTestId("endpoint-groups");
    fireEvent.click(within(list).getByText("Huddle 1"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(2));
    fireEvent.input(screen.getByLabelText("Search endpoints"), { target: { value: "codec" } });
    await waitFor(() => expect(rowLabels(list)).toEqual([expect.stringContaining("Codec LAN")]));
    // A click while searching closes the group, and clearing the search puts
    // back the group you had opened.
    fireEvent.click(within(list).getByText("Huddle 1"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(0));
    fireEvent.input(screen.getByLabelText("Search endpoints"), { target: { value: "" } });
    await waitFor(() => expect(rowLabels(list)).toHaveLength(2));
    // A new search opens its groups again, the one closed under the last included.
    fireEvent.click(within(list).getByText("Huddle 1"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(0));
    fireEvent.input(screen.getByLabelText("Search endpoints"), { target: { value: "display" } });
    await waitFor(() => expect(rowLabels(list)).toEqual([expect.stringContaining("Display LAN")]));
  });

  it("groups by location or transport, each group with its count and down badge", async () => {
    mount(seed);
    await screen.findByTestId("endpoint-summary");
    const headers = () => screen.getAllByTestId("endpoint-group").map((g) => g.querySelector("button")!.textContent);
    expect(headers()).toEqual(["Huddle 121 down", "No system3"]);
    fireEvent.change(screen.getByLabelText("Group by"), { target: { value: "transport" } });
    await waitFor(() => expect(headers()).toEqual(["icmp31 down", "http1", "snmp1"]));
  });

  it("shows 50 rows of an open group, then Show more", async () => {
    const many = Array.from({ length: PAGE_ROWS + 10 }, (_, i) => up(`e-${i}`, { label: `Device ${i}`, ...huddle }));
    mount(() => many);
    await screen.findByTestId("endpoint-summary");
    const list = screen.getByTestId("endpoint-groups");
    fireEvent.click(within(list).getByText("Huddle 1"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(PAGE_ROWS));
    fireEvent.click(within(list).getByText("Show more (10 left)"));
    await waitFor(() => expect(rowLabels(list)).toHaveLength(PAGE_ROWS + 10));
  });

  it("opens and filters a campus-size outpost without a stall", async () => {
    // 2,500 endpoints: 278 rooms of 9, every 50th down.
    const campus = Array.from({ length: 2500 }, (_, i) =>
      up(`e-${i}`, {
        label: `Room ${Math.floor(i / 9)} device ${i % 9}`,
        system: `room-${Math.floor(i / 9)}`,
        system_label: `Room ${Math.floor(i / 9)}`,
        reach: i % 50 === 0 ? { value: "down", changed_at: ago(60_000) } : { value: "up", changed_at: ago(3_600_000) },
      }),
    );
    const t0 = performance.now();
    mount(() => campus);
    await screen.findByTestId("endpoint-summary");
    const opened = performance.now() - t0;
    expect(countOf("down")).toBe("50down");
    const t1 = performance.now();
    fireEvent.click(stateButton("down"));
    await waitFor(() => expect(rowLabels(screen.getByTestId("endpoint-groups"))).toHaveLength(50));
    const filtered = performance.now() - t1;
    console.info(`campus outpost: 2500 endpoints opened in ${Math.round(opened)} ms, filtered to the down in ${Math.round(filtered)} ms (jsdom)`);
    expect(opened).toBeLessThan(5_000);
    expect(filtered).toBeLessThan(5_000);
  });
});

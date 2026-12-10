import { describe, it, expect, vi } from "vitest";
import { render, fireEvent, screen } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ReachabilityPanel from "./ReachabilityPanel";
import { type Reachability } from "../lib/reachability";
import { type Endpoint } from "../lib/endpoints";
import { serve, type Server, type Table } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { Router, Route } from "@solidjs/router";
import { tipOf } from "../test-tip";

// The panel is read-only and derives state/strip/reason client-side from the
// real API fields. Data is seeded into the query cache so no server is needed.
const nowIso = new Date().toISOString();
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();

const seed: Reachability = {
  component: "disp-1",
  endpoints: [
    {
      endpoint: "disp-1-tcp",
      transport: "tcp",
      address: "10.20.4.11:5000",
      outpost: "outpost-a",
      reachability: { value: "up", ts: nowIso },
      layers: [
        { layer: "ping", check: "icmp-reachable", value: "up", detail: "12.0 ms", ts: nowIso },
        { layer: "port", check: "tcp-open", value: "open", detail: "3.1 ms", ts: nowIso },
      ],
      history: [{ ts: ago(120_000), value: "up" }],
    },
    {
      endpoint: "disp-1-icmp",
      transport: "icmp",
      address: "10.20.4.11",
      outpost: "outpost-a",
      reachability: { value: "down", ts: nowIso },
      layers: [
        { layer: "ping", check: "icmp-reachable", value: "up", ts: nowIso },
        { layer: "port", check: "tcp-open", value: "closed", ts: nowIso },
      ],
      history: [
        { ts: ago(120_000), value: "up" },
        { ts: ago(30_000), value: "down" },
      ],
    },
  ],
};

// What the API answers: the component's reachability and its endpoints, plus
// the reads an expanded row (the endpoint detail body) makes.
let current: Server;
const settle = () => current.settle();

function api(data: Reachability, endpoints: Endpoint[], over: Table = {}) {
  current = serve({
    "/auth/me": { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] },
    "/components/{name}/reachability": data,
    "/endpoints": { endpoints },
    "/drivers": { drivers: [] },
    "/metric-types": { metric_types: [] },
    "/components/{name}/metrics": { metrics: [] },
    "/components/{name}/properties": { properties: [] },
    ...over,
  });
  return current;
}

// The expanded row is the endpoint detail body (#2436), which reads the
// endpoint by id: every row carries one, and the endpoints list holds it.
function withIds(data: Reachability) {
  const rows = data.endpoints.map((e, i) => ({ ...e, id: e.id ?? uuidFor(`${data.component}-${e.endpoint}-${i}`) }));
  const endpoints = rows.map((e) => ({ id: e.id, name: e.endpoint, transport: e.transport, component_id: data.component, component: data.component, outpost: e.outpost })) as Endpoint[];
  return { data: { ...data, endpoints: rows }, endpoints };
}

async function mount(data: Reachability = seed) {
  const w = withIds(data);
  const server = api(w.data, w.endpoints);
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="/*" component={() => <ReachabilityPanel name={data.component} />} />
      </Router>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("ReachabilityPanel", () => {
  // An endpoint answering every probe since an old transition (#931): the
  // pill reads responding and "last checked" is its newest probe sample.
  it("ages a long-up endpoint by its newest sample, not its last transition", async () => {
    const old = ago(21 * 60_000);
    const { getByText, queryByText } = await mount({
      component: "disp-2",
      endpoints: [{
        endpoint: "disp-2-tcp", transport: "tcp", outpost: "outpost-a",
        reachability: { value: "up", ts: old },
        last_seen: ago(5_000),
        layers: [{ layer: "port", check: "tcp-open", value: "open", ts: ago(5_000) }],
        history: [{ ts: old, value: "up" }],
      }],
    });
    expect(getByText("responding")).toBeTruthy();
    expect(queryByText("stale")).toBeNull();
    fireEvent.click(getByText("disp-2-tcp"));
    await settle();
    expect(getByText(/last checked/).textContent).not.toMatch(/21 ?m/);
  });

  it("renders the endpoint count and a state pill per endpoint", async () => {
    const { getByText, getAllByText } = await mount();
    expect(getByText("2 endpoints")).toBeTruthy();
    expect(getByText("responding")).toBeTruthy();
    expect(getByText("down")).toBeTruthy();
    // both endpoints render as type · endpoint fragments
    expect(getAllByText(/10\.20\.4\.11/).length).toBeGreaterThan(0);
  });

  it("shows an availability strip with an uptime hint", async () => {
    const { getAllByText } = await mount();
    // the icmp interface (up 120s->30s, down 30s->now) is ~75% up
    expect(getAllByText(/% up/).length).toBe(2);
  });

  it("expands a row to the gate breakdown and the reason line for a down endpoint", async () => {
    const { getByText, queryByText } = await mount();
    // reason line hidden until expanded
    expect(queryByText(/service down, box up/i)).toBeNull();
    // expand the down (icmp) interface row via its name button
    fireEvent.click(getByText("disp-1-icmp"));
    await settle();
    expect(getByText(/service down, box up/i)).toBeTruthy();
    // the gate breakdown lists the layer checks and the state line
    expect(getByText("icmp-reachable")).toBeTruthy();
    expect(getByText("tcp-open")).toBeTruthy();
    // the outpost that probes it, in the endpoint detail body
    expect(getByText("outpost-a")).toBeTruthy();
  });

  it("derives stale and unknown health results client-side", async () => {
    const stale: Reachability = {
      component: "c2",
      endpoints: [
        { endpoint: "i-stale", transport: "tcp", reachability: { value: "up", ts: ago(600_000) }, layers: [], history: [] },
        { endpoint: "i-unknown", transport: "tcp", reachability: null, layers: [], history: [] },
      ],
    };
    const { getByText } = await mount(stale);
    expect(getByText("stale")).toBeTruthy();
    expect(getByText("unknown")).toBeTruthy();
  });

  it("shows the empty state when a component has no endpoints", async () => {
    const { getByText } = await mount({ component: "c3", endpoints: [] });
    expect(getByText(/no endpoints on this component/i)).toBeTruthy();
  });
});

// The panel doubles as the component's Interfaces management surface: it shows an
// "Add endpoint" header affordance and a per-row "Manage" affordance ONLY when the
// component detail passes their callbacks (which it gates on interface:create /
// interface:read). A row maps to its interface id via the seeded interfaces list,
// matched by component_id (#627): the console addresses this panel by the
// component's uuid now (two components can share a name, ADR-0062), so the
// interfaces list is matched on component_id, not the component name.
const compId = uuidFor("comp-disp-1");
const ifaceSeed: Endpoint[] = [
  { id: uuidFor("if-1"), name: "disp-1-tcp", transport: "tcp", component: "disp-1", component_id: compId },
  { id: uuidFor("if-2"), name: "disp-1-icmp", transport: "icmp", component: "disp-1", component_id: compId },
];

async function mountManaged(opts: { onAdd?: () => void; onOpenEndpoint?: (id: string) => void }) {
  const server = api(seed, ifaceSeed);
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <ReachabilityPanel name={compId} onAdd={opts.onAdd} onOpenEndpoint={opts.onOpenEndpoint} />
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("ReachabilityPanel management affordances", () => {
  it("shows the Add endpoint affordance only when onAdd is provided", async () => {
    const { queryByText, unmount } = await mountManaged({});
    expect(queryByText("Add endpoint")).toBeNull();
    unmount();
    const onAdd = vi.fn();
    await mountManaged({ onAdd });
    fireEvent.click(screen.getByText("Add endpoint"));
    expect(onAdd).toHaveBeenCalledOnce();
  });

  it("surfaces a per-row Manage affordance that opens the endpoint by id", async () => {
    const opened: string[] = [];
    await mountManaged({ onOpenEndpoint: (id) => opened.push(id) });
    // No Manage affordance without the callback.
    fireEvent.click(screen.getByLabelText("Manage disp-1-tcp"));
    expect(opened).toEqual([uuidFor("if-1")]);
  });

  it("omits the Manage affordance when onOpenEndpoint is absent", async () => {
    await mountManaged({});
    expect(screen.queryByLabelText("Manage disp-1-tcp")).toBeNull();
  });
});

// Two interfaces of ONE protocol on one component: their derived names are the
// only thing the platform gives them, and it gives them the same one. The label
// is what tells them apart, and an interface without one still reads its derived
// name verbatim rather than a prettified version of it (#613).
describe("ReachabilityPanel identity", () => {
  const twoOfAKind: Reachability = {
    component: "codec-1",
    endpoints: [
      { endpoint: "ssh", label: "Control processor", transport: "ssh", address: "10.0.0.9:22", outpost: "outpost-a", reachability: null, layers: [], history: [] },
      { endpoint: "ssh", transport: "ssh", address: "10.0.0.10:22", outpost: "outpost-a", reachability: null, layers: [], history: [] },
    ],
  };

  it("reads the label where there is one and the derived name where there is not", async () => {
    await mount(twoOfAKind);
    expect(screen.getByText("Control processor")).toBeTruthy();
    // The unlabelled row still says `ssh`, exactly, in its identity line.
    expect(screen.getAllByText("ssh").length).toBeGreaterThan(0);
    expect(screen.queryByText("Ssh")).toBeNull();
  });
});

// The layer-7 rungs (#812) read as the ladder (#1059, ADR-0158): the ping,
// the transport rung, and the login only once a credential was tried, so a
// plain tcp endpoint's row carries no login rung.
describe("the layer-7 rungs", () => {
  it("reads the ladder from the read, the login rung only where a credential was tried", async () => {
    await mount({
      component: compId,
      endpoints: [
        {
          endpoint: "ssh", transport: "ssh", address: "10.0.0.9:22",
          reachability: { value: "up", ts: new Date().toISOString() },
          responsive: { value: "up", ts: new Date().toISOString() },
          authenticated: { value: "no", ts: new Date().toISOString() },
          layers: [], history: [],
        },
        { endpoint: "disp-1-tcp", transport: "tcp", reachability: null, layers: [], history: [] },
      ],
    });
    const groups = screen.getAllByRole("group", { name: /reachability ladder/i });
    const rungsOf = (g: HTMLElement) => [...g.querySelectorAll<HTMLElement>("[data-testid=ladder-rung]")].map((r) => `${r.dataset.rung}:${r.dataset.status}`);
    expect(rungsOf(groups[0])).toEqual(["reachable:unknown", "responsive:pass", "authenticated:fail"]);
    expect(rungsOf(groups[1])).toEqual(["reachable:unknown", "responsive:unknown"]);
  });

  // The pill ages with a clock of its own, not with the data (#934): a poll
  // returning the same answer must still let it go stale.
  it("lets the pill go stale as time passes with the data unchanged", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    try {
      const t0 = new Date().toISOString();
      const { getByText, queryByText } = await mount({
        component: "disp-3",
        endpoints: [{ endpoint: "disp-3-tcp", transport: "tcp", outpost: "outpost-a", reachability: { value: "up", ts: t0 }, last_seen: t0, layers: [], history: [] }],
      } as unknown as Reachability);
      expect(getByText("responding")).toBeTruthy();
      await vi.advanceTimersByTimeAsync(200_000);
      expect(queryByText("responding")).toBeNull();
      expect(getByText("stale")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });
});

// A held session on the Endpoints panel (#1059): the pill on the row, and for
// a rejected or down session the reason beneath it without expanding, since a
// session the outpost will not leave on its own is the row's whole story.
describe("a held session on the row", () => {
  const telnetRow = (state: "up" | "rejected", lastSeen = new Date().toISOString()) => ({
    id: uuidFor("if-telnet"), endpoint: "telnet", transport: "telnet", outpost: "outpost-a", last_seen: lastSeen,
    reachability: { value: "up", ts: lastSeen }, responsive: { value: "up", ts: lastSeen },
    ...(state === "rejected"
      ? { authenticated: { value: "no", ts: lastSeen }, session: { state, ts: lastSeen, reason: "auth: auth rejected" }, rejection: { rung: "authenticated" as const, class: "auth", ts: "2026-10-23T11:58:00.000Z" } }
      : { session: { state, ts: lastSeen } }),
    layers: [], history: [],
  });

  it("wears the session pill and shows a rejected session's reason and Retry, unexpanded", async () => {
    await mount({ component: compId, endpoints: [telnetRow("rejected")] });
    expect(screen.getByTestId("session-pill").dataset.state).toBe("rejected");
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: auth rejected");
    expect(screen.getByRole("button", { name: /retry/i })).toBeTruthy();
  });

  // The expanded body renders no notice of its own in the row host (#2436): the
  // row's own notice, above the body, is the one place a refusal reads, so
  // expanding a rejected row must neither drop the reason nor repeat it.
  it("keeps a rejected session's reason on an expanded row, once", async () => {
    await mount({ component: compId, endpoints: [telnetRow("rejected")] });
    fireEvent.click(screen.getByRole("button", { expanded: false }));
    await settle();
    expect(screen.getByTestId("endpoint-detail").dataset.host).toBe("row");
    expect(screen.getAllByTestId("session-reason")).toHaveLength(1);
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: auth rejected");
  });

  it("shows no notice for an up session", async () => {
    await mount({ component: compId, endpoints: [telnetRow("up")] });
    expect(screen.getByTestId("session-pill").dataset.state).toBe("up");
    expect(screen.queryByTestId("session-notice")).toBeNull();
  });

  // The component's view polls this read every five seconds and every poll
  // hands back fresh objects (last_seen moves), so rows are kept by endpoint,
  // not by object: an expanded row, and a retry waiting on its session, must
  // survive the next poll.
  it("keeps an expanded row open across a poll that hands back fresh objects", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const row = (ts?: string) => ({ ...telnetRow("up", ts), id: uuidFor("telnet-row") });
    const server = api({ component: compId, endpoints: [row()] }, [{ id: uuidFor("telnet-row"), name: "telnet", transport: "telnet", component_id: compId, component: "panel-1", outpost: "outpost-a" } as Endpoint]);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router>
          <Route path="/*" component={() => <ReachabilityPanel name={compId} />} />
        </Router>
      </QueryClientProvider>
    ));
    await server.settle();
    const toggle = screen.getByRole("button", { expanded: false });
    fireEvent.click(toggle);
    await server.settle();
    expect(screen.getByTestId("endpoint-detail")).toBeTruthy();
    server.set("/components/{name}/reachability", { component: compId, endpoints: [row(new Date(Date.now() + 5_000).toISOString())] });
    await server.reload(qc);
    expect(document.body.contains(toggle)).toBe(true);
    expect(screen.getByTestId("endpoint-detail")).toBeTruthy();
  });
});

// #1110: an endpoint gated by its reachability probe alone holds no session,
// and its refusal shows beneath the row the same way, unexpanded: the reason,
// Retry, and the way into the endpoint; a row with neither a session nor a
// gate carries no notice and no empty slot.
describe("a probe's gate on the row, no session held", () => {
  const snmpRow = (gated: boolean) => ({
    id: uuidFor("if-snmp"), endpoint: "snmp", label: "Panel SNMP", transport: "snmp", address: "127.60.0.9:10161", outpost: "outpost-a", last_seen: nowIso,
    reachability: { value: gated ? "down" : "up", ts: nowIso }, responsive: { value: gated ? "down" : "up", ts: nowIso },
    ...(gated
      ? { authenticated: { value: "no", ts: nowIso }, rejection: { rung: "authenticated" as const, class: "auth", ts: nowIso, reason: "auth: the agent answered authorizationError for the community" } }
      : {}),
    layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: nowIso }],
    history: [],
  });

  it("shows the refusal's reason and Retry beneath the row, with no session pill", async () => {
    await mount({ component: compId, endpoints: [snmpRow(true)] });
    expect(screen.queryByTestId("session-pill")).toBeNull();
    expect(screen.getByTestId("session-notice").dataset.state).toBe("rejected");
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: the agent answered authorizationError for the community");
    expect(screen.getByRole("button", { name: /retry/i })).toBeTruthy();
  });

  it("carries no notice slot on a row that is neither gated nor holding a session", async () => {
    const { container } = await mount({ component: compId, endpoints: [snmpRow(false)] });
    expect(screen.queryByTestId("session-notice")).toBeNull();
    expect(container.querySelector("[data-testid=endpoint-notice-slot]")).toBeNull();
  });
});

// A tls endpoint (#1035): its breakdown teaches the handshake, the
// certificate's days left and how the endpoint verifies, and a skipped
// verification is visible on the row without expanding it.
describe("a tls endpoint", () => {
  const key = "SHA256:" + "Q".repeat(43);
  const tlsRow = (mode: string, daysLeft?: number) => ({
    endpoint: "tls",
    label: "Panel over TLS",
    transport: "tls",
    address: "127.60.0.9:51326",
    outpost: "outpost-a",
    last_seen: nowIso,
    reachability: { value: "up", ts: nowIso },
    responsive: { value: "up", ts: nowIso },
    layers: [{ layer: "port", check: "tcp-open", value: "open", detail: "0.4 ms", ts: nowIso }],
    history: [{ ts: ago(120_000), value: "up" }],
    tls: { mode, key: mode === "pin" ? key : undefined, handshake_ms: 12.5, expires: "2026-11-03T12:00:00Z", days_left: daysLeft },
  });

  it("lists the handshake, the days left and the pinned key in the breakdown", async () => {
    const { getByText } = await mount({ component: "panel-1", endpoints: [tlsRow("pin", 10.02)] });
    fireEvent.click(getByText("Panel over TLS"));
    await settle();
    expect(getByText("handshake")).toBeTruthy();
    expect(getByText(/12\.5 ms/)).toBeTruthy();
    expect(getByText("10 days left")).toBeTruthy();
    expect(getByText("pinned on first use")).toBeTruthy();
    expect(await tipOf(getByText(/SHA256:/, { selector: "[tabindex]" }))).toBe(key);
  });

  // The handshake row follows the latest probe: a handshake time from an
  // earlier answer is not this probe's, so a transport that stopped
  // answering reads not answered, never "answered" beside a red dot.
  it("reads a handshake the latest probe did not get as not answered", async () => {
    const row = { ...tlsRow("pin", 10), responsive: { value: "down", ts: nowIso } };
    const { getByText, queryByText } = await mount({ component: "panel-1", endpoints: [row] });
    fireEvent.click(getByText("Panel over TLS"));
    await settle();
    expect(getByText("not answered")).toBeTruthy();
    expect(queryByText("answered")).toBeNull();
    expect(queryByText(/12\.5 ms/)).toBeNull();
  });

  it("marks a certificate inside a month amber", async () => {
    const { getByText, getByTestId } = await mount({ component: "panel-1", endpoints: [tlsRow("pin", 12)] });
    fireEvent.click(getByText("Panel over TLS"));
    await settle();
    expect(getByTestId("tls-cert").dataset.tone).toBe("warn");
  });

  it("shows a skipped verification on the row, unexpanded", async () => {
    const { getByText, queryByText } = await mount({ component: "panel-1", endpoints: [tlsRow("skip", 300)] });
    expect(getByText("unverified")).toBeTruthy();
    expect(queryByText("handshake")).toBeNull();
    fireEvent.click(getByText("Panel over TLS"));
    await settle();
    expect(getByText("not verified")).toBeTruthy();
  });

  // Review of #1035, finding 4: under a certificate gate the probe connects
  // only, so the read withholds the last accepted certificate's facts; the
  // row says the offered certificate is refused rather than "none yet".
  it("reads a refused certificate under a certificate gate", async () => {
    const row = { ...tlsRow("pin", undefined), rejection: { rung: "responsive" as const, class: "certificate", ts: "2026-10-23T11:58:00.000Z", pinned_key: key, offered_key: "SHA256:" + "Z".repeat(43) } };
    const { getByText, getByTestId, queryByText } = await mount({ component: "panel-1", endpoints: [row] });
    fireEvent.click(getByText("Panel over TLS"));
    await settle();
    expect(getByText("the offered certificate is refused")).toBeTruthy();
    expect(queryByText("no certificate accepted yet")).toBeNull();
    expect(getByTestId("tls-cert").dataset.tone).toBe("bad");
    // Beneath the gate only the TCP connect runs: the handshake row says so,
    // rather than an earlier probe's answer or its absence.
    expect(getByText("not tried beneath the gate")).toBeTruthy();
    expect(queryByText(/12\.5 ms/)).toBeNull();
  });

  it("says nothing of tls on a row that is not tls", async () => {
    const { queryByText, getByText } = await mount();
    fireEvent.click(getByText("disp-1-tcp"));
    await settle();
    expect(queryByText("handshake")).toBeNull();
    expect(queryByText("unverified")).toBeNull();
  });
});

// A udp endpoint has no port to open (#1037): its transport rung is the
// driver's request answered, so the breakdown lists that rung (the layer the
// state follows), and a down one explains itself.
describe("a udp endpoint", () => {
  const udpRow = (answered: boolean) => ({
    endpoint: "udp",
    label: "Panel over UDP",
    transport: "udp",
    address: "127.60.0.9:51327",
    outpost: "outpost-a",
    last_seen: nowIso,
    reachability: { value: answered ? "up" : "down", ts: nowIso },
    responsive: { value: answered ? "up" : "down", ts: nowIso },
    layers: [
      { layer: "ping", check: "icmp-reachable", value: "up", ts: nowIso },
      // The read serves the request rung as a layer, timed while answered.
      { layer: "request", check: "endpoint-responsive", value: answered ? "up" : "down", detail: answered ? "0.7 ms" : undefined, ts: nowIso },
    ],
    history: [{ ts: ago(120_000), value: answered ? "up" : "down" }],
  });

  it("lists the request rung in the breakdown, once, with its round trip", async () => {
    const { getByText, getByTestId, queryAllByText } = await mount({ component: "panel-1", endpoints: [udpRow(true)] });
    fireEvent.click(getByText("Panel over UDP"));
    await settle();
    const row = getByTestId("request-rung");
    expect(row.textContent).toMatch(/request/);
    expect(row.textContent).toMatch(/answered/);
    expect(row.textContent).not.toMatch(/not answered/);
    expect(row.textContent).toMatch(/0\.7 ms/);
    expect(queryAllByText("endpoint-responsive")).toHaveLength(0);
  });

  it("reads an unanswered request down and says why", async () => {
    const { getByText, getByTestId } = await mount({ component: "panel-1", endpoints: [udpRow(false)] });
    fireEvent.click(getByText("Panel over UDP"));
    await settle();
    expect(getByTestId("request-rung").textContent).toMatch(/not answered/);
    expect(getByText(/request goes unanswered/)).toBeTruthy();
  });

  it("reads a gated request rung as refused beneath the gate", async () => {
    const row = { ...udpRow(false), rejection: { rung: "responsive" as const, class: "auth", ts: "2026-10-23T11:58:00.000Z" } };
    const { getByText, getByTestId } = await mount({ component: "panel-1", endpoints: [row] });
    fireEvent.click(getByText("Panel over UDP"));
    await settle();
    expect(getByTestId("request-rung").textContent).toMatch(/refused/);
    expect(getByTestId("request-rung").textContent).not.toMatch(/not answered/);
  });

  it("names an snmp endpoint's rung its get", async () => {
    const row = { ...udpRow(true), endpoint: "snmp", label: "Panel SNMP", transport: "snmp" };
    const { getByText, getByTestId } = await mount({ component: "panel-1", endpoints: [row] });
    fireEvent.click(getByText("Panel SNMP"));
    await settle();
    expect(getByTestId("request-rung").textContent).toMatch(/get/);
    expect(getByTestId("request-rung").textContent).toMatch(/answered/);
  });

  it("reads an snmp get beneath its auth gate as refused, not unanswered", async () => {
    const row = { ...udpRow(false), endpoint: "snmp", label: "Panel SNMP", transport: "snmp", rejection: { rung: "authenticated" as const, class: "auth", ts: "2026-10-23T11:58:00.000Z" } };
    const { getByText, getByTestId } = await mount({ component: "panel-1", endpoints: [row] });
    fireEvent.click(getByText("Panel SNMP"));
    await settle();
    expect(getByTestId("request-rung").textContent).toMatch(/refused/);
    expect(getByTestId("request-rung").textContent).not.toMatch(/not answered/);
  });

  it("lists no request rung on a row with a port", async () => {
    const { getByText, queryByTestId } = await mount();
    fireEvent.click(getByText("disp-1-tcp"));
    await settle();
    expect(queryByTestId("request-rung")).toBeNull();
  });
});

// An endpoint with a null state says why (#981): beneath the row, without
// expanding it, with a link to where the operator fixes it. The panel sits in
// the app's router, so these mount inside one for the link.
describe("ReachabilityPanel pending reason", () => {
  async function mountPending(endpoint: Reachability["endpoints"][number]) {
    const data: Reachability = { component: "panel-1", endpoints: [endpoint] };
    const server = api(data, []);
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const r = render(() => (
      <QueryClientProvider client={qc}>
        <Router>
          <Route path="*" component={() => <ReachabilityPanel name={data.component} />} />
        </Router>
      </QueryClientProvider>
    ));
    await server.settle();
    return r;
  }

  it("explains an endpoint with no outpost and links to the Outposts page", async () => {
    const { getByTestId } = await mountPending({
      endpoint: "panel-1-icmp", transport: "icmp", reachability: null, pending: "no-outpost", layers: [], history: [],
    });
    const notice = getByTestId("endpoint-pending-notice");
    expect(notice.textContent).toMatch(/no outpost is assigned/i);
    expect(notice.querySelector("a")?.getAttribute("href")).toMatch(/\/outposts$/);
  });

  it("names the outpost an endpoint awaits its first probe from, linking its blade", async () => {
    const { getByTestId } = await mountPending({
      endpoint: "panel-1-icmp", transport: "icmp", outpost: "edge-1", reachability: null, pending: "awaiting-probe", layers: [], history: [],
    });
    const notice = getByTestId("endpoint-pending-notice");
    expect(notice.textContent).toContain("edge-1");
    expect(notice.querySelector("a")?.getAttribute("href")).toMatch(/\/outposts\?open=edge-1$/);
  });

  it("shows no reason once the endpoint has a state", async () => {
    const { queryByTestId } = await mountPending({
      endpoint: "panel-1-icmp", transport: "icmp", outpost: "edge-1", reachability: { value: "up", ts: nowIso }, layers: [], history: [],
    });
    expect(queryByTestId("endpoint-pending-notice")).toBeNull();
  });
});

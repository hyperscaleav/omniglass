import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { createSignal } from "solid-js";
import SessionNotice from "./SessionNotice";
import { type Me } from "../lib/auth";
import { reachabilityQuery, type ReachEndpoint } from "../lib/reachability";
import { markRetryPending } from "../lib/session";
import { useRead } from "../lib/read";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { isOff } from "../test-tip";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";

// A changed key, trusted from the console (#1078). A session rejected for a
// changed ssh host key names both keys, read off the gate as data (never out
// of the reason), and offers Trust this key behind endpoint:retry. Trusting is
// a security decision, so it confirms first, teaching why a key changes; the
// confirm sends exactly the key it showed, and a key that changed while it was
// open is never sent. The API is a fake server.

// The clock stands still (#3499), so every age below is exact.
freezeClock();
const now = FROZEN_NOW;
const compId = uuidFor("comp-ssh-panel");
const epId = uuidFor("ep-ssh");
const pinned = "SHA256:" + "P".repeat(43);
const offered = "SHA256:" + "O".repeat(43);
const offeredAgain = "SHA256:" + "Q".repeat(43);

const hostKeyRejected = (over: Partial<ReachEndpoint> = {}): ReachEndpoint => ({
  id: epId,
  endpoint: "ssh",
  label: "Panel SSH",
  transport: "ssh",
  outpost: "edge-hq",
  last_seen: ago(2_000),
  reachability: { value: "up", ts: ago(60_000) },
  responsive: { value: "up", ts: ago(60_000) },
  // The reason names other keys: a notice that parsed the prose would show them.
  session: { state: "rejected", ts: ago(30_000), reason: `host-key: the host key changed: pinned SHA256:${"x".repeat(43)}, offered SHA256:${"y".repeat(43)}` },
  rejection: { rung: "responsive", class: "host-key", ts: "2026-10-23T11:58:00.000Z", pinned_key: pinned, offered_key: offered },
  layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(2_000) }],
  history: [],
  ...over,
});

const operator: Me = { user: { id: "p1", kind: "person" }, permissions: ["*:read", "endpoint:update", "endpoint:retry"], grants: [] };
const viewer: Me = { user: { id: "p2", kind: "person" }, permissions: ["*:read"], grants: [] };

const retryPath = `/endpoints/${epId}:retry`;
const ok = () => ({ id: epId, name: "ssh", transport: "ssh" });
const trusts = (server: { callsTo(m: string, p: string): unknown[] }) => server.callsTo("POST", retryPath);

async function mount(start: ReachEndpoint, me: Me | null = operator, retry: unknown = ok()) {
  const server = serve({
    "/auth/me": me ?? new Response(null, { status: 401 }),
    "/components/{name}/reachability": { component: "panel", endpoints: [start] },
    "/endpoints": { endpoints: [] },
    [`POST ${retryPath}`]: retry,
  });
  const [iface, setIface] = createSignal(start);
  // The component page reads the reachability the notice sits on; a trust must
  // make it read again.
  const Reachability = () => {
    useRead(reachabilityQuery, () => [compId] as const);
    return null;
  };
  render(() => (
    <>
      <Reachability />
      <SessionNotice iface={iface()} component={compId} now={now} />
    </>
  ));
  await server.settle();
  const reads = () => server.callsTo("GET", `/components/${compId}/reachability`).length;
  return { setIface, reads, server };
}

const trustButton = () => screen.getByRole("button", { name: "Trust this key" }) as HTMLButtonElement;
const dialog = () => screen.getByRole("alertdialog");
// The confirm's own button, found inside the dialog: the trigger shares its name, and
// Kobalte hides the page outside a modal a frame after it opens, not on open.
const confirmButton = () => within(dialog()).getByRole("button", { name: "Trust this key" }) as HTMLButtonElement;

describe("PinnedKeyNotice", async () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    // A retry in hand is kept past a test; none is in hand at the start of one.
    markRetryPending(epId, { ts: "none", at: 0 });
  });

  it("names the pinned and the offered key from the gate, never from the reason", async () => {
    await mount(hostKeyRejected());
    const notice = screen.getByTestId("pinned-key-notice");
    expect(screen.getByTestId("pinned-key").textContent).toBe(pinned);
    expect(screen.getByTestId("offered-key").textContent).toBe(offered);
    expect(notice.textContent).not.toContain("x".repeat(43));
    expect(screen.getByText("The host key changed")).toBeTruthy();
  });

  it("teaches each key on its label", async () => {
    await mount(hostKeyRejected());
    const tip = screen.getByRole("button", { name: "More about Offered host key" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    tip.focus();
    expect(await screen.findByText(/presented instead/i)).toBeTruthy();
  });

  it("confirms before trusting, teaching why a key changes, and Cancel sends nothing", async () => {
    const { server } = await mount(hostKeyRejected());
    fireEvent.click(trustButton());
    const d = dialog();
    expect(d.textContent).toContain(pinned);
    expect(d.textContent).toContain(offered);
    expect(d.textContent).toMatch(/Panel SSH/);
    // Each cause is a chip that teaches itself.
    const mitm = screen.getByRole("button", { name: "Man in the middle" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    mitm.focus();
    expect(await screen.findByText(/answering in its place/i)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await new Promise((r) => setTimeout(r, 20));
    expect(trusts(server)).toHaveLength(0);
  });

  it("trusts exactly the offered key it showed, then waits on the session", async () => {
    const { reads, server } = await mount(hostKeyRejected());
    expect(reads()).toBe(1);
    fireEvent.click(trustButton());
    fireEvent.click(confirmButton());
    await waitFor(() => expect(trusts(server)).toHaveLength(1));
    expect(server.callsTo("POST", retryPath)[0].body).toEqual({ host_key: offered });
    await waitFor(() => expect(reads()).toBe(2));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    // Until the session moves, neither Trust nor Retry can stack a second redial.
    await waitFor(() => expect(isOff(trustButton())).toBe(true));
    expect(isOff(screen.getByRole("button", { name: /retry/i }))).toBe(true);
  });

  // The stale offered key: the component's key changed again while the
  // confirm was open. The confirm keeps showing the key it opened with, says
  // the offer moved, and will not send a key the operator did not read.
  it("never sends a key that changed while the confirm was open", async () => {
    const { setIface, server } = await mount(hostKeyRejected());
    fireEvent.click(trustButton());
    setIface(hostKeyRejected({ rejection: { rung: "responsive", class: "host-key", ts: "2026-10-23T11:58:00.000Z", pinned_key: pinned, offered_key: offeredAgain } }));
    const d = dialog();
    await waitFor(() => expect(screen.getByRole("alert").textContent).toMatch(/offers a different key/i));
    expect(d.textContent).toContain(offered);
    const confirm = confirmButton();
    expect(isOff(confirm)).toBe(true);
    fireEvent.click(confirm);
    await new Promise((r) => setTimeout(r, 20));
    expect(trusts(server)).toHaveLength(0);
  });

  it("says why the server refused a trust, in the confirm", async () => {
    await mount(
      hostKeyRejected(),
      operator,
      new Response(JSON.stringify({ title: "Conflict", status: 409, detail: `the component now offers ${offeredAgain}, not the key sent` }), {
        status: 409,
        headers: { "Content-Type": "application/problem+json" },
      }),
    );
    fireEvent.click(trustButton());
    fireEvent.click(confirmButton());
    expect((await screen.findByRole("alert")).textContent).toContain(offeredAgain);
    expect(screen.getByRole("alertdialog")).toBeTruthy();
  });

  it("greys Trust with its reason for a caller without endpoint:retry, and never opens or calls", async () => {
    const { server } = await mount(hostKeyRejected(), viewer);
    expect(isOff(trustButton())).toBe(true);
    expect(screen.getByLabelText(/trusting a key needs the endpoint:retry permission/i)).toBeTruthy();
    fireEvent.click(trustButton());
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await new Promise((r) => setTimeout(r, 20));
    expect(trusts(server)).toHaveLength(0);
    // The keys are still read: a viewer can tell the operator what changed.
    expect(screen.getByTestId("offered-key").textContent).toBe(offered);
  });

  it("offers no trust for a refusal that is not about a key", async () => {
    await mount(hostKeyRejected({ session: { state: "rejected", ts: ago(30_000), reason: "auth: auth rejected" }, rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" } }));
    expect(screen.queryByTestId("pinned-key-notice")).toBeNull();
    expect(screen.queryByRole("button", { name: "Trust this key" })).toBeNull();
    expect(screen.getByTestId("session-reason").textContent).toBe("auth: auth rejected");
  });
});

// #1110: a changed key the reachability probe met, on an endpoint holding no
// session (an ssh probe's host key, a pinned tls certificate's key), reads the
// same: both keys from the gate, Trust this key behind endpoint:retry, and the
// trust waits on the gate rather than a session there is none of.
describe("PinnedKeyNotice for a probe's gate, no session held", async () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    // A retry in hand is kept past a test; none is in hand at the start of one.
    markRetryPending(epId, { ts: "none", at: 0 });
  });

  it.each([
    ["ssh", "host-key", "The host key changed"],
    ["tls", "certificate", "The certificate key changed"],
  ] as const)("names both keys of a %s probe's refusal and trusts the offered one", async (transport, cls, heading) => {
    const probe = hostKeyRejected({
      endpoint: transport,
      transport,
      session: undefined,
      rejection: { rung: "responsive", class: cls, ts: ago(40_000), pinned_key: pinned, offered_key: offered, reason: `${cls}: the key changed` },
    });
    const { reads, server } = await mount(probe);
    expect(screen.getByText(heading)).toBeTruthy();
    expect(screen.getByTestId("pinned-key").textContent).toBe(pinned);
    expect(screen.getByTestId("offered-key").textContent).toBe(offered);
    expect(screen.getByRole("button", { name: /retry/i })).toBeTruthy();
    fireEvent.click(trustButton());
    fireEvent.click(confirmButton());
    await waitFor(() => expect(trusts(server)).toHaveLength(1));
    expect(trusts(server)[0]).toMatchObject({ body: { host_key: offered } });
    await waitFor(() => expect(reads()).toBe(2));
    await waitFor(() => expect(isOff(trustButton())).toBe(true));
  });

  it("greys Trust for a caller without endpoint:retry, the keys still read", async () => {
    await mount(hostKeyRejected({ session: undefined, rejection: { rung: "responsive", class: "host-key", ts: ago(40_000), pinned_key: pinned, offered_key: offered } }), viewer);
    expect(isOff(trustButton())).toBe(true);
    expect(screen.getByTestId("offered-key").textContent).toBe(offered);
  });
});

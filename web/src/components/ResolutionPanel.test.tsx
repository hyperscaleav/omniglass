import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ResolutionPanel from "./ResolutionPanel";
import { type Member } from "../lib/members";
import { type ResolvedSecret, type ResolvedTag } from "../lib/resolution";
import { serve, type Req } from "../testing/server";

// The panel answers "why is this value what it is". A resolved value is the
// survivor of a cascade, so every candidate comes back and the panel has to show
// the winner, the tier it won from, and what it beat.
const tags: ResolvedTag[] = [
  // The system band wins over a location binding it shadows.
  { key: "environment", value: "prod", owner_kind: "system", owner_name: "boardroom-a", band: 2, depth: 0, winner: true },
  { key: "environment", value: "staging", owner_kind: "location", owner_name: "boardroom", band: 1, depth: 0, winner: false },
  { key: "owner", value: "av-team", owner_kind: "platform", owner_name: "", band: 0, depth: 0, winner: true },
] as ResolvedTag[];

const shared: Member[] = [
  { system: "boardroom-a", component: "shared-bar", primary: true, system_count: 2 },
  { system: "boardroom-b", component: "shared-bar", primary: false, system_count: 2 },
] as Member[];

const solo: Member[] = [
  { system: "boardroom-a", component: "solo-bar", primary: true, system_count: 1 },
] as Member[];

async function mount(opts: { members?: Member[]; rows?: ResolvedTag[]; name?: string; secrets?: ResolvedSecret[]; tagsFor?: (system: string | null) => ResolvedTag[] } = {}) {
  const name = opts.name ?? "shared-bar";
  const rows = opts.rows ?? tags;
  const server = serve({
    "/components/{name}/memberships": { memberships: opts.members ?? shared },
    "/components/{name}/effective-tags": (req: Req) => ({ tags: opts.tagsFor ? opts.tagsFor(req.query.get("system")) : rows }),
    "/components/{name}/effective-variables": { variables: [] },
    "/components/{name}/effective-secrets": { secrets: opts.secrets ?? [] },
  });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <ResolutionPanel component={name} />
    </QueryClientProvider>
  ));
  await server.settle();
  return { ...r, server };
}

describe("ResolutionPanel", () => {
  it("shows the winning value and the tier it came from", async () => {
    const { getByText } = await mount();
    expect(getByText("environment")).toBeTruthy();
    expect(getByText("prod")).toBeTruthy();
    expect(getByText(/from system boardroom-a/)).toBeTruthy();
  });

  // A value that looks wrong is usually a value that won from the wrong tier, so
  // what it beat is shown rather than hidden behind an expander.
  it("shows what the winner shadowed", async () => {
    const { getByText } = await mount();
    expect(getByText(/staging from location boardroom/)).toBeTruthy();
  });

  // The install-wide tier is `platform` (ADR-0057). This fixture said `global`,
  // a value the API stopped producing at that rename, and the label said `global`
  // too, so the two were stale together and the test passed all the way through.
  it("names the platform tier for a value nothing overrode", async () => {
    const { getByText } = await mount();
    expect(getByText(/from platform/)).toBeTruthy();
  });

  // The selector is why this panel exists, and it must appear only when there is
  // genuinely a choice to make.
  it("offers a system selector when the component serves more than one", async () => {
    const { getByLabelText } = await mount();
    const sel = getByLabelText("Resolve against") as HTMLSelectElement;
    expect([...sel.options].map((o) => o.value)).toContain("boardroom-b");
    expect(sel.options[0].textContent).toContain("its default");
  });

  // The single-system case is nearly every component and must not pay for the
  // shared one.
  it("offers no selector when the component serves exactly one system", async () => {
    const { queryByLabelText, queryByText } = await mount({ members: solo, name: "solo-bar" });
    expect(queryByLabelText("Resolve against")).toBeNull();
    expect(queryByText(/resolves differently for each/)).toBeNull();
  });

  it("re-resolves against the chosen system", async () => {
    const lab: ResolvedTag[] = [
      { key: "environment", value: "lab", owner_kind: "system", owner_name: "boardroom-b", band: 2, depth: 0, winner: true },
    ] as ResolvedTag[];
    const { getByLabelText, findByText, server } = await mount({ tagsFor: (system) => (system === "boardroom-b" ? lab : tags) });
    fireEvent.change(getByLabelText("Resolve against"), { target: { value: "boardroom-b" } });
    await server.settle();
    // Only the tag cascade takes a system: a variable resolves against the
    // primary membership and a secret has no system band, so neither must
    // carry the parameter.
    const reads = server.calls.filter((c) => c.path.includes("/effective-"));
    expect(reads.some((c) => c.path.endsWith("effective-tags") && c.query.includes("system=boardroom-b"))).toBe(true);
    expect(reads.filter((c) => !c.path.endsWith("effective-tags")).every((c) => !c.query.includes("system="))).toBe(true);
    expect(await findByText("lab")).toBeTruthy();
  });

  it("says so plainly when nothing reaches the component", async () => {
    const { getByText } = await mount({ rows: [], members: solo, name: "solo-bar" });
    expect(getByText("No values reach this component.")).toBeTruthy();
  });

  // Secrets that win from the platform band reach every component; they sit
  // behind a toggle so what applies to this one is what is listed (#2439).
  it("keeps platform secrets behind Show platform values", async () => {
    const secrets = [
      { name: "sim-snmp", owner_kind: "platform", owner_name: "", band: 0, depth: 0, winner: true },
      { name: "platform-ntp", owner_kind: "platform", owner_name: "", band: 0, depth: 0, winner: true },
      { name: "device-login", owner_kind: "component", owner_name: "solo-bar", band: 3, depth: 0, winner: true },
    ] as ResolvedSecret[];
    const { queryByText, getByText, getByTestId } = await mount({ members: solo, name: "solo-bar", secrets });
    expect(queryByText("sim-snmp")).toBeNull();
    expect(getByText("device-login")).toBeTruthy();
    expect(queryByText("platform-ntp")).toBeNull();
    fireEvent.click(getByTestId("platform-values-toggle"));
    expect(getByText("sim-snmp")).toBeTruthy();
    expect(getByText("platform-ntp")).toBeTruthy();
  });

  it("says only platform values apply when nothing else resolves", async () => {
    const secrets = [{ name: "sim-snmp", owner_kind: "platform", owner_name: "", band: 0, depth: 0, winner: true }] as ResolvedSecret[];
    const { getByText, queryByText } = await mount({ members: solo, name: "solo-bar", rows: [], secrets });
    expect(getByText("Only platform values apply.")).toBeTruthy();
    expect(queryByText("No values reach this component.")).toBeNull();
  });
});

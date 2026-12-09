import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import CatalogShell from "./CatalogShell";
import { CATALOG_GROUPS } from "../lib/catalog";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";

// The Catalog shell: a layout route wrapping every catalog page in the
// two-column chrome. The subrail is NAVIGATION, not a filter: each entry is a
// link to the catalog's own routed page (which renders in the right pane with
// its real FilterBar, create button, and blades), Overview leads to /catalog,
// and the URL stays canonical (/products, /metrics, ...). Groups, membership,
// order, labels, gates, and count sources all come from the CATALOG_GROUPS
// table in lib/catalog.ts, the same table the Overview cards derive from, so
// the two surfaces can never drift. Counts ride the catalogs' own shared
// list-query keys (one cache with the pages); a gated entry drops, and with it
// its query; an emptied group drops its header; secret types keep no entry at
// all (the standing ruling), though /secret-types still renders in the pane.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "view" }, permissions: ["*:read"], grants: [] };
const meWith = (permissions: string[]): Me => ({ user: { id: "u-x", kind: "person" }, permissions, grants: [] });

// Rows only need a length: the subrail renders counts, never row fields.
const rows = (n: number) => Array.from({ length: n }, (_, i) => ({ name: `row-${i}` }));

// Every subrail catalog's list route and the field its answer carries, with a
// distinct count, so each count on the subrail names the catalog it came from.
const COUNTS: [string, string, number][] = [
  ["/products", "products", 2],
  ["/vendors", "vendors", 1],
  ["/drivers", "drivers", 8],
  ["/standards", "standards", 4],
  ["/location-types", "location_types", 5],
  ["/metric-types", "metric_types", 12],
  ["/property-types", "properties", 7],
  ["/event-types", "event_types", 15],
  ["/command-types", "command_types", 6],
  ["/notification-types", "notification_types", 2],
  ["/action-rules", "action_rules", 4],
  ["/notification-targets", "notification_targets", 3],
  ["/severity-levels", "severity_levels", 5],
  ["/tags", "tags", 9],
];

// The template catalog list the Templates slot counts: five standard templates,
// the one kind (ADR-3287).
const TEMPLATE_ROWS = Array.from({ length: 5 }, (_, i) => ({ name: `st-${i}`, kind: "standard_template" }));

// An answer that never arrives: the catalog's count must stay absent.
const never = () => new Promise<never>(() => {});

async function mount(me: Me = owner, opts: { url?: string; hang?: string[] } = {}) {
  window.history.replaceState(null, "", opts.url ?? "/catalog");
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const table: Record<string, unknown> = {
    "/auth/me": me,
    "/templates": { templates: TEMPLATE_ROWS },
    // The event rules count is both tiers together, the calc rules count likewise.
    "/event-rules": { event_rules: rows(2) },
    "/system-event-rules": { system_event_rules: rows(1) },
    "/calc-rules": { calc_rules: rows(1) },
    "/system-calc-rules": { calc_rules: rows(1) },
    "/component-types": { component_types: [] },
    "/system-types": { system_types: [] },
  };
  for (const [route, field, n] of COUNTS) table[route] = opts.hang?.includes(route) ? never : { [field]: rows(n) };
  const server = serve(table);
  const result = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route component={CatalogShell}>
          <Route path="/catalog" component={() => <div>overview lands here</div>} />
          <Route path="/metrics" component={() => <div>metrics page body</div>} />
          <Route path="*" component={() => <div>some page body</div>} />
        </Route>
      </Router>
    </QueryClientProvider>
  ));
  if (!opts.hang) await server.settle();
  return { ...result, qc, server };
}

const nav = () => screen.getByRole("navigation", { name: "Catalog sections" });
const hrefs = () => [...nav().querySelectorAll("a")].map((a) => a.getAttribute("href"));

describe("CatalogShell", () => {
  afterEach(() => vi.restoreAllMocks());

  // #2431 item 9: under 1100 px the subrail folds behind a button that names the
  // section you are in, closed by default, opening in place and closing again on
  // navigation. Wide, the button is hidden and the rail always shows (classes:
  // jsdom has no layout, so the breakpoint rule is pinned on them).
  it("folds the subrail behind a toggle at narrow widths", async () => {
    await mount(owner, { url: "/metrics" });
    const toggle = screen.getByRole("button", { name: /^Catalog:/ });
    expect(toggle.textContent).toContain("Catalog: Metrics");
    expect(toggle.className).toContain("min-[1100px]:hidden");
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(nav().className).toContain("hidden");
    expect(nav().className).toContain("min-[1100px]:block");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(nav().classList.contains("hidden")).toBe(false);
    fireEvent.click(nav().querySelector('a[href="/properties"]')!);
    await waitFor(() => expect(toggle.getAttribute("aria-expanded")).toBe("false"));
    expect(toggle.textContent).toContain("Catalog: Properties");
  });

  it("renders the subrail as links: Overview first, then the groups from the table, in order", async () => {
    await mount();
    // Overview leads, before any group header.
    const list = nav().querySelector("ul")!;
    expect(list.children[0].textContent).toContain("Overview");
    expect(list.children[0].querySelector("a")!.getAttribute("href")).toBe("/catalog");

    // The group headers, in the table's order (small-caps menu titles).
    const headers = [...nav().querySelectorAll(".menu-title")].map((h) => h.textContent);
    expect(headers).toEqual(CATALOG_GROUPS.map((g) => g.header));

    // Every entry, in column order, as a LINK to its canonical route. The two
    // Templates slots open the one Templates page filtered to their kinds (#1329).
    expect(hrefs()).toEqual([
      "/catalog",
      "/metrics", "/properties", "/event-types",
      "/command-types", "/event-rules", "/calc-rules", "/severity-levels", "/notifications", "/action-rules", "/notification-targets",
      "/vendors", "/products", "/drivers", "/component-types",
      "/standards", "/system-types", "/templates",
      "/location-types",
      "/tags",
    ]);
    // The location-type entry reads "Types" (the Locations header says where it lives).
    expect(nav().querySelector('a[href="/location-types"]')!.textContent).toContain("Types");
  });

  it("renders the routed page in the right pane beside the subrail", async () => {
    await mount(owner, { url: "/metrics" });
    expect(screen.getByText("metrics page body")).toBeInTheDocument();
    expect(nav()).toBeInTheDocument();
  });

  it("marks the entry matching the route active", async () => {
    await mount(owner, { url: "/metrics" });
    expect(nav().querySelector('a[href="/metrics"]')!.className).toContain("menu-active");
    expect(nav().querySelector('a[href="/catalog"]')!.className).not.toContain("menu-active");
    expect(nav().querySelector('a[href="/properties"]')!.className).not.toContain("menu-active");
  });

  it("marks Overview active at /catalog", async () => {
    await mount(owner, { url: "/catalog" });
    expect(nav().querySelector('a[href="/catalog"]')!.className).toContain("menu-active");
    expect(nav().querySelector('a[href="/metrics"]')!.className).not.toContain("menu-active");
  });

  it("shows live counts from the shared query keys, absent until a catalog resolves", async () => {
    // A catalog whose answer never arrives: its count must be absent, not
    // an invented zero, while its neighbors show theirs.
    await mount(owner, { hang: ["/drivers"] });
    await waitFor(() => expect(nav().querySelector('a[href="/metrics"]')!.textContent).toContain("12"));
    expect(nav().querySelector('a[href="/metrics"]')!.textContent).toContain("12");
    expect(nav().querySelector('a[href="/tags"]')!.textContent).toContain("9");
    expect(nav().querySelector('a[href="/drivers"]')!.textContent).toBe("Drivers");
  });

  it("renders the Templates slot live, counting the catalog list, and Notifications as a live link (#618)", async () => {
    await mount();
    expect([...nav().querySelectorAll("button[disabled]")]).toHaveLength(0);
    expect(nav().querySelector(`a[href="/templates"]`)!.textContent).toBe("Templates5");
    // Notifications went live (#618): a plain link with its count.
    const a = nav().querySelector(`a[href="/notifications"]`)!;
    expect(a.textContent).toContain("2");
    expect(a.textContent).not.toContain("soon");
    // Rules went live (#921): a plain link with its count, no soon treatment.
    const rules = nav().querySelector(`a[href="/event-rules"]`)!;
    expect(rules.textContent).toContain("3");
    expect(rules.textContent).not.toContain("soon");
  });

  it("lights the Templates slot on its page", async () => {
    await mount(owner, { url: "/templates" });
    const active = [...nav().querySelectorAll("a.menu-active")].map((a) => a.getAttribute("href"));
    expect(active).toEqual(["/templates"]);
  });

  it("offers no secret-types entry, per the standing ruling", async () => {
    await mount();
    expect(nav().querySelector('a[href="/secret-types"]')).toBeNull();
    expect(within(nav()).queryByText("Secret types")).toBeNull();
  });

  it("keeps every entry for a *:read floor viewer but Targets, the one slot off the read floor (#1346)", async () => {
    await mount(viewer);
    expect(hrefs()).toHaveLength(19);
    expect(hrefs()).toContain("/action-rules");
    // notification_target is a sensitive resource: *:read does not reach it.
    expect(hrefs()).not.toContain("/notification-targets");
    expect([...nav().querySelectorAll("button[disabled]")]).toHaveLength(0);
  });

  it("drops a gated entry (and never creates its query) and drops an emptied group's header", async () => {
    const { qc, server } = await mount(meWith(["metric_type:read"]));
    // Only the ungated Overview and the one readable catalog keep their links
    // (Rules, Notifications and the Templates slots are gated on their reads).
    expect(hrefs()).toEqual(["/catalog", "/metrics"]);
    // Every other group's entries are gated away, so their headers drop too.
    const headers = [...nav().querySelectorAll(".menu-title")].map((h) => h.textContent);
    expect(headers).toEqual(["Telemetry"]);
    // The structural fact: the gated catalog's count query was never created,
    // so no fetch can ever have been on its path.
    expect(qc.getQueryCache().find({ queryKey: ["tags"] })).toBeUndefined();
    expect(server.callsTo("GET", "/tags")).toHaveLength(0);
  });
});
